package instructions

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"unicode"
)

// Byte limits alone do not bound work on empty files. Share the limit
// across visible lookups and distinct hidden references in all sources.
const maxScopedIncludes = 16 << 10

var errIncludeLimit = errors.New("instruction files exceed the include limit of 16,384 checks")

func (r *scopedReader) countInclude() error {
	if r.includes >= maxScopedIncludes {
		return errIncludeLimit
	}
	r.includes++

	return nil
}

// Scan the same bytes as the digest, including fences that opened in
// the displayed prefix. Keep only complete references outside that prefix.
// A final directive split by the cutoff is verified under its full name.
type hiddenScan struct {
	reader  *scopedReader
	visible int
	fence   includeFence
	line    sourceLine
	seen    map[string]bool
	refs    []string
}

// Parts arrive on UTF-8 boundaries. Retain at most one path, even when
// the source consists of a single multi-megabyte line. As in includeRef,
// interior spaces or tabs make an @ line prose. Leading and trailing
// whitespace can span arbitrarily many chunks.
type sourceLine struct {
	head         []byte
	end          int // through the last non-space, saturating above maxPathBytes
	space, prose bool
}

func (l *sourceLine) add(part []byte) {
	if len(l.head) == 0 {
		part = bytes.TrimLeftFunc(part, unicode.IsSpace)
	}
	if len(part) == 0 {
		return
	}
	// Non-directive lines need only the three-byte fence marker.
	first := part[0]
	if len(l.head) > 0 {
		first = l.head[0]
	}
	if first != '@' {
		l.head = append(l.head, part[:min(len(part), 3-len(l.head))]...)
		return
	}
	if text := bytes.TrimRightFunc(part, unicode.IsSpace); len(text) > 0 {
		l.end = len(l.head) + len(text)
		l.prose = l.prose || l.space || bytes.ContainsAny(text, " \t")
	}
	l.space = l.space || bytes.ContainsAny(part, " \t")
	l.head = append(l.head, part[:min(len(part), 1+maxPathBytes-len(l.head))]...)
}

func (s *hiddenScan) consume(chunk []byte, last bool) error {
	for len(chunk) > 0 {
		part, rest, newline := bytes.Cut(chunk, []byte{'\n'})
		s.visible -= len(part)
		s.line.add(part)
		if !newline {
			break
		}
		if err := s.finishLine(); err != nil {
			return err
		}
		s.visible--
		chunk = rest
	}
	if last {
		return s.finishLine()
	}

	return nil
}

func (s *hiddenScan) finishLine() error {
	line := s.line
	s.line = sourceLine{head: line.head[:0]}
	if s.fence.skip(string(line.head[:min(3, len(line.head))])) || s.visible >= 0 || line.prose || line.end < 2 || line.head[0] != '@' {
		return nil
	}
	if line.end > len(line.head) {
		return fmt.Errorf("cannot verify overlong include: %w", fs.ErrInvalid)
	}
	name := line.head[1:line.end]
	if s.seen[string(name)] {
		return nil
	}
	if err := s.reader.countInclude(); err != nil {
		return err
	}
	if s.seen == nil {
		s.seen = map[string]bool{}
	}
	ref := string(name)
	s.seen[ref] = true
	s.refs = append(s.refs, ref)

	return nil
}

// Hidden edges contribute only to the source version. They cannot spend
// display room or claim a later visible include by path or inode.
func (x *includer) verifyHidden(refs []string, path string, depth int) error {
	for _, ref := range refs {
		target, err := x.resolve(filepath.Dir(path), ref)
		if err == nil && depth < MaxIncludeDepth {
			err = x.verifyOnly(target, depth+1)
		}
		if err != nil {
			return fmt.Errorf("cannot verify include %q: %w", ref, err)
		}
	}

	return nil
}

// A duplicate can keep its display note while needing a separate check.
// An alias in another directory can have different relative descendants.
// A shorter route may bring more descendants within the depth limit.
func (x *includer) covered(target string, id includeIDs, depth int) bool {
	if own, frozen := x.reserved(target, id); own || frozen {
		return true
	}
	if prior := x.verified[target]; prior != 0 && prior <= depth {
		return true
	}
	if local := x.files[id.local]; local != "" {
		target = local
	} else if alias := x.files[id.file]; alias != "" && filepath.Dir(alias) == filepath.Dir(target) {
		target = alias
	}

	return x.seen[target] != 0 && x.seen[target] <= depth
}

func (x *includer) verifyDuplicate(target string, id includeIDs, depth int) error {
	if x.scoped == nil || depth > MaxIncludeDepth || x.covered(target, id, depth) {
		return nil
	}
	if err := x.scoped.countInclude(); err != nil {
		return err
	}

	return x.verifyOnly(target, depth)
}

func (x *includer) verifyOnly(target string, depth int) error {
	if x.covered(target, includeIDs{}, depth) {
		return nil
	}
	truncated := x.scoped.truncated
	src, err := x.read(target, 0, func(id includeIDs) bool { return x.covered(target, id, depth) })
	x.scoped.truncated = truncated
	if err != nil {
		return err
	}
	if x.verified == nil {
		x.verified = make(map[string]int)
	}
	x.verified[target] = depth

	return x.verifyHidden(src.hidden, target, depth)
}
