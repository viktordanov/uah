package instructions

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"hash"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unicode/utf8"
)

// Only the configured prefix enters the prompt. Hash the whole file,
// including its hidden tail, before approval and just before a write.
// Bound all files together so large or growing inputs fail closed.
const maxRuleScan = 8 << 20

var errRuleScan = errors.New("instruction files exceed the 8 MiB verification limit")

type scopedReader struct {
	root      *os.Root
	aliases   []RootAlias
	workspace string // trusted relative path, only during a project refresh
	left      int64
	includes  int
	buffer    []byte // shared by sequential reads, including recursive verification
	version   hash.Hash
	identity  string
	linked    string // verified in-root target of a selected rule
	truncated bool
}

var errRuleLink = errors.New("cannot verify instruction link inside the trusted root")

// Keep the full name for pinned reads. Only the exact workspace prefix
// may be left out when checking a project reference for hidden names.
// In particular, a sibling under a protected ancestor stays protected.
func belowWorkspace(workspace, rel string) string {
	if workspace != "" {
		if rest, ok := strings.CutPrefix(rel, workspace+string(filepath.Separator)); ok {
			return rest
		}
	}

	return rel
}

// Only the rule filename selected on the trusted chain can be read
// directly in a protected ancestor. References and link targets cannot.
func (r *scopedReader) allowed(rel string, rule bool) bool {
	if !filepath.IsLocal(rel) {
		return false
	}
	if rule && r.workspace != "" {
		dir := filepath.Dir(rel)
		onChain := dir == "." || dir == r.workspace || strings.HasPrefix(r.workspace, dir+string(filepath.Separator))

		return onChain && allowedPath(filepath.Base(rel)) && pathPrefix(rel, false) != ""
	}

	return allowedPath(belowWorkspace(r.workspace, rel))
}

type scopedSource struct {
	data   []byte   // startup bytes, or scoped prefix with one lookahead byte
	hidden []string // complete directives omitted from the prefix
}

// read never follows a link at open. Only a selected instruction file
// may refer to a plain file by one safe link. An @ include must name
// an ordinary file directly.
func (r *scopedReader) read(rel string, limit int, rule bool, skip func(includeIDs) bool) (scopedSource, error) {
	if rule {
		r.linked = ""
	}
	if !r.allowed(rel, rule) {
		return scopedSource{}, fs.ErrPermission
	}
	dir, err := r.directory(filepath.Dir(rel))
	if err != nil {
		return scopedSource{}, err
	}
	if dir != r.root {
		defer dir.Close()
	}
	name := filepath.Base(rel)
	info, err := dir.Lstat(name)
	if err != nil {
		return scopedSource{}, err
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		if !rule {
			return scopedSource{}, errRuleLink
		}

		return r.linkedRule(dir, rel, limit)
	}
	if !info.Mode().IsRegular() {
		return scopedSource{}, fs.ErrNotExist
	}
	f, err := dir.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return scopedSource{}, err
	}
	defer f.Close()
	current, err := f.Stat()
	if err != nil || !os.SameFile(info, current) {
		return scopedSource{}, fs.ErrInvalid
	}

	r.identity = includeIdentity(current)
	if skip != nil {
		// Use the pinned parent, never a second lookup by path.
		parent, err := dir.Stat(".")
		if err != nil {
			return scopedSource{}, err
		}
		if skip(expansionIDs(r.identity, includeIdentity(parent))) {
			return scopedSource{}, nil
		}
	}
	if current.Size() > r.left {
		return scopedSource{}, errRuleScan
	}

	return r.content(f, limit)
}

// Pin each parent before descending. OpenRoot confines the lookup and
// SameFile prevents a replaced directory from redirecting it through an
// alias to a protected directory inside the root.
func (r *scopedReader) directory(path string) (*os.Root, error) {
	dir := r.root
	for part := range strings.SplitSeq(path, string(filepath.Separator)) {
		if part == "." {
			continue
		}
		next, err := childDirectory(dir, part)
		if dir != r.root {
			dir.Close()
		}
		if err != nil {
			return nil, err
		}
		dir = next
	}

	return dir, nil
}

func childDirectory(dir *os.Root, name string) (*os.Root, error) {
	info, err := dir.Lstat(name)
	if err != nil {
		return nil, err
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		return nil, errRuleLink
	}
	if !info.IsDir() {
		return nil, fs.ErrNotExist
	}
	child, err := dir.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	opened, err := child.Stat(".")
	if err != nil || !os.SameFile(info, opened) {
		child.Close()

		return nil, fs.ErrInvalid
	}

	return child, nil
}

// Resolve the link syntactically, never by probing a destination outside
// the root. A broken or indirect link is uncertain, not a deletion.
func (r *scopedReader) linkedRule(dir *os.Root, rel string, limit int) (scopedSource, error) {
	target, err := dir.Readlink(filepath.Base(rel))
	if err != nil {
		return scopedSource{}, errRuleLink
	}
	base := filepath.Dir(rel)
	if filepath.IsAbs(target) {
		if filepath.Clean(target) != target {
			return scopedSource{}, errRuleLink
		}
		base = "."
		target, err = filepath.Rel(r.root.Name(), r.absoluteTarget(target))
		if err != nil || !filepath.IsLocal(target) {
			return scopedSource{}, errRuleLink
		}
	} else if !visibleRuleTarget(target) {
		return scopedSource{}, errRuleLink
	}
	path := filepath.Join(base, target)
	if !r.allowed(path, false) || !visibleRuleTarget(belowWorkspace(r.workspace, path)) {
		return scopedSource{}, errRuleLink
	}
	r.linked = path
	data, err := r.read(path, limit, false, nil)
	if errors.Is(err, fs.ErrNotExist) {
		return scopedSource{}, errRuleLink
	}

	return data, err
}

// Allow a leading ../ within the root. A later one could hide a link
// or a protected component when the target is cleaned.
func visibleRuleTarget(path string) bool {
	if !utf8.ValidString(path) || strings.HasSuffix(path, string(filepath.Separator)) || filepath.Base(path) == "." || filepath.Base(path) == ".." {
		return false
	}
	leading := true
	for name := range strings.SplitSeq(filepath.ToSlash(path), "/") {
		switch name {
		case ".", "":
		case "..":
			if !leading {
				return false
			}
		default:
			if strings.HasPrefix(name, ".") {
				return false
			}
			leading = false
		}
	}

	return true
}

func (r *scopedReader) content(f *os.File, limit int) (scopedSource, error) {
	sum := sha256.New()
	// Count even a failed read or a file rejected by the UTF-8 check.
	budget := io.LimitedReader{R: f, N: r.left + 1}
	defer func() { r.left = budget.N - 1 }()
	stream := io.TeeReader(&budget, sum)
	data, err := io.ReadAll(io.LimitReader(stream, int64(limit)+1))
	if err != nil {
		return scopedSource{}, err
	}
	source := scopedSource{data: data}
	if len(data) > limit {
		r.truncated = true
		scan := hiddenScan{reader: r, visible: lineCut(string(data[:limit]), limit)}
		if err := scan.verifyText(stream, data); err != nil {
			return scopedSource{}, err
		}
		source.hidden = scan.refs
	}
	if budget.N == 0 {
		return scopedSource{}, errRuleScan
	}
	_, _ = r.version.Write(sum.Sum(nil))
	if len(data) <= limit && !utf8.Valid(data) {
		return scopedSource{}, errRuleUTF8
	}

	return source, nil
}

// The text budget can split a rune. Validate its continuation and the
// rest of the hashed file in bounded chunks. A short invalid suffix or
// a genuinely incomplete final rune must never look like truncation.
func (scan *hiddenScan) verifyText(stream io.Reader, prefix []byte) error {
	if scan.reader.buffer == nil {
		scan.reader.buffer = make([]byte, 32<<10)
	}
	buf := scan.reader.buffer
	r := io.MultiReader(bytes.NewReader(prefix), stream)
	carry := 0
	for {
		n, err := io.ReadFull(r, buf[carry:])
		size := carry + n
		end := size
		if err == nil {
			// With a full chunk the last rune might span the next read.
			for i := size - 1; i >= size-(utf8.UTFMax-1); i-- {
				if utf8.RuneStart(buf[i]) {
					if !utf8.FullRune(buf[i:size]) {
						end = i
					}
					break
				}
			}
		}
		if !utf8.Valid(buf[:end]) {
			return errRuleUTF8
		}
		if scanErr := scan.consume(buf[:end], err != nil); scanErr != nil {
			return scanErr
		}
		switch err {
		case nil:
			carry = copy(buf, buf[end:size])
		case io.EOF, io.ErrUnexpectedEOF:
			return nil
		default:
			return err
		}
	}
}

var errRuleUTF8 = errors.New("instructions are not UTF-8")
