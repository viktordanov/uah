package instructions

import (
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
	workspace string // trusted relative path, only during a project refresh
	left      int64
	version   hash.Hash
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

// read never follows a link at open. Only a selected instruction file
// may refer to a plain file by one safe link. An @ include must name
// an ordinary file directly.
func (r *scopedReader) read(rel string, limit int, rule bool) ([]byte, error) {
	if rule {
		r.linked = ""
	}
	if !r.allowed(rel, rule) {
		return nil, fs.ErrPermission
	}
	dir, err := r.directory(filepath.Dir(rel))
	if err != nil {
		return nil, err
	}
	if dir != r.root {
		defer dir.Close()
	}
	name := filepath.Base(rel)
	info, err := dir.Lstat(name)
	if err != nil {
		return nil, err
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		if !rule {
			return nil, errRuleLink
		}

		return r.linkedRule(dir, rel, limit)
	}
	if !info.Mode().IsRegular() {
		return nil, fs.ErrNotExist
	}
	if info.Size() > r.left {
		return nil, errRuleScan
	}
	f, err := dir.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	current, err := f.Stat()
	if err != nil || !os.SameFile(info, current) {
		return nil, fs.ErrInvalid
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
func (r *scopedReader) linkedRule(dir *os.Root, rel string, limit int) ([]byte, error) {
	target, err := dir.Readlink(filepath.Base(rel))
	if err != nil {
		return nil, errRuleLink
	}
	base := filepath.Dir(rel)
	if filepath.IsAbs(target) {
		if filepath.Clean(target) != target {
			return nil, errRuleLink
		}
		base = "."
		target, err = filepath.Rel(r.root.Name(), target)
		if err != nil || !filepath.IsLocal(target) {
			return nil, errRuleLink
		}
	} else if !visibleRuleTarget(target) {
		return nil, errRuleLink
	}
	path := filepath.Join(base, target)
	if !r.allowed(path, false) || !visibleRuleTarget(belowWorkspace(r.workspace, path)) {
		return nil, errRuleLink
	}
	r.linked = path
	data, err := r.read(path, limit, false)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, errRuleLink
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

func (r *scopedReader) content(f *os.File, limit int) ([]byte, error) {
	sum := sha256.New()
	stream := io.TeeReader(io.LimitReader(f, r.left+1), sum)
	data, err := io.ReadAll(io.LimitReader(stream, int64(limit)+1))
	if err != nil {
		return nil, err
	}
	var tail int64
	if len(data) > limit {
		r.truncated = true
		tail, err = io.Copy(io.Discard, stream)
		if err != nil {
			return nil, err
		}
	}
	r.left -= int64(len(data)) + tail
	if r.left < 0 {
		return nil, errRuleScan
	}
	_, _ = r.version.Write(sum.Sum(nil))
	// A bounded read can finish partway through the last rune. Reject
	// other invalid text, including binary @ references, before expansion.
	end := len(data)
	if end > limit {
		for end > 0 && len(data)-end < utf8.UTFMax-1 && !utf8.Valid(data[:end]) {
			end--
		}
	}
	if !utf8.Valid(data[:end]) {
		return nil, errors.New("instructions are not UTF-8")
	}

	return data, nil
}
