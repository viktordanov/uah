package instructions

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"unicode/utf8"
)

// Scope loads rules for paths under one trusted directory. It never
// discovers a new project root or follows a link to another checkout.
type Scope struct {
	Root              string
	FallbackFilenames []string
	MaxBytes          int
}

// Rule applies only to Directory and its descendants. An empty File
// means the directory has no rules now (it may have had some earlier).
type Rule struct {
	Directory, File, Text string
	Truncated             bool
	// Version tracks the file and loaded includes independently of the display budget.
	Version string
}

// ForPaths looks only along the ancestors of the given paths. A task
// may name a new file, so a missing suffix still has existing ancestors.
// IncludeRoot also checks the scope root (for refreshing the files from
// the system prompt). The ordinary nested lookup starts below it.
func (s Scope) ForPaths(paths []string, includeRoot bool) ([]Rule, error) {
	if len(paths) == 0 {
		return nil, nil
	}
	root, err := os.OpenRoot(s.Root)
	if err != nil {
		return nil, fmt.Errorf("open instruction root: %w", err)
	}
	defer root.Close()
	dirs, err := s.ancestors(root, paths, includeRoot, false)
	if err != nil {
		return nil, err
	}

	return s.rules(root, dirs)
}

const maxDirectories = 128

var errTooManyDirs = errors.New("too many directories to check for instructions; use fewer paths")

// Refresh follows recent task paths and rechecks every retained directory
// directly. Each set has its own cap. The ancestors of a deep path cannot
// crowd a known rule out, and a vanished directory produces an empty rule.
// Both sets share the same source and display budgets.
func (s Scope) Refresh(paths, known []string) ([]Rule, error) {
	if len(paths) == 0 && len(known) == 0 {
		return nil, nil
	}
	if len(known) > maxDirectories {
		return nil, errTooManyDirs
	}
	root, err := os.OpenRoot(s.Root)
	if err != nil {
		return nil, fmt.Errorf("open instruction root: %w", err)
	}
	defer root.Close()
	dirs, err := s.ancestors(root, paths, false, true)
	if err != nil && !errors.Is(err, errTooManyDirs) {
		return nil, err
	}
	for _, path := range known {
		dir, err := filepath.Rel(s.Root, path)
		if err == nil && dir != "." && filepath.IsLocal(dir) && allowedPath(dir) {
			dirs = append(dirs, dir)
		}
	}
	slices.Sort(dirs)

	return s.rules(root, slices.Compact(dirs))
}

func (s Scope) rules(root *os.Root, dirs []string) ([]Rule, error) {
	limit := s.MaxBytes
	if limit <= 0 || limit > DefaultMaxBytes {
		limit = DefaultMaxBytes
	}
	reader := &scopedReader{root: root, left: maxRuleScan, version: sha256.New()}
	perFile := limit
	var rules []Rule
	for _, dir := range dirs {
		rule, err := s.rule(reader, dir, perFile, limit)
		if err != nil {
			return nil, err
		}
		limit -= len(rule.Text)
		rules = append(rules, rule)
	}

	return rules, nil
}

func (s Scope) ancestors(root *os.Root, paths []string, includeRoot, task bool) ([]string, error) {
	seen := map[string]bool{}
	var dirs []string
	if includeRoot {
		dirs = append(dirs, ".")
		seen["."] = true
	}
	for _, path := range paths {
		rel := path
		if filepath.IsAbs(path) {
			var err error
			rel, err = filepath.Rel(s.Root, path)
			if err != nil {
				continue
			}
		}
		rel = eligiblePrefix(rel)
		if !filepath.IsLocal(rel) {
			continue
		}
		dir := "."
		for part := range strings.SplitSeq(filepath.Clean(rel), string(filepath.Separator)) {
			dir = filepath.Join(dir, part)
			if dir == "." || seen[dir] {
				continue
			}
			info, err := root.Lstat(dir)
			if errors.Is(err, fs.ErrNotExist) || (task && errors.Is(err, syscall.ENAMETOOLONG)) {
				break
			}
			if err != nil {
				return nil, fmt.Errorf("check instruction directory %q: %w", dir, err)
			}
			if !info.IsDir() {
				break // regular file or symlink
			}
			if len(dirs) >= maxDirectories {
				return dirs, errTooManyDirs
			}
			seen[dir] = true
			dirs = append(dirs, dir)
		}
	}
	slices.Sort(dirs) // a parent precedes its children even for a move

	return dirs, nil
}

func (s Scope) rule(reader *scopedReader, dir string, perFile, limit int) (Rule, error) {
	reader.version.Reset()
	reader.truncated = false
	rule := Rule{Directory: filepath.Join(s.Root, dir)}
	for _, name := range append([]string{"AGENTS.override.md", "AGENTS.md"}, s.FallbackFilenames...) {
		if name == "" || name == "." || !allowedPath(name) || strings.ContainsAny(name, `/\`) {
			continue
		}
		path := filepath.Join(dir, name)
		data, err := reader.read(path, perFile)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return Rule{}, fmt.Errorf("read instructions from %q: %w", path, err)
		}
		if len(data) == 0 {
			continue
		}
		if len(data) <= perFile && strings.TrimSpace(string(data)) == "" {
			break
		}
		x := newIncluder(nil)
		x.scoped = reader
		rule.File = filepath.Join(s.Root, path)
		x.own[rule.File] = true
		// Expand within one fixed per-file ceiling. Other files can
		// reduce the displayed prefix but never change the source identity.
		body := instructionPrefix(string(data), perFile)
		rule.Text, _ = x.expand(strings.TrimSpace(body), rule.File, 0)
		if reader.left < 0 {
			return Rule{}, errRuleScan
		}
		fmt.Fprintf(reader.version, "%s\x00%s", rule.File, rule.Text)
		rule.Version = hex.EncodeToString(reader.version.Sum(nil)[:12])
		rule.Truncated = reader.truncated || len(rule.Text) > limit
		if len(rule.Text) > limit {
			rule.Text = cutAt(rule.Text, limit)
		}

		break
	}

	return rule, nil
}

// instructionPrefix drops an incomplete final @ line. Its shortened
// spelling could name a different file.
func instructionPrefix(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	head := cutAt(text, limit)
	end := strings.LastIndexByte(head, '\n') + 1
	if text[len(head)] != '\n' && strings.HasPrefix(strings.TrimSpace(head[end:]), "@") {
		return head[:end]
	}

	return head
}

// Only the configured prefix enters the prompt. Hash the whole file,
// including its hidden tail, before approval and just before a write.
// Bound all files together so large or growing inputs fail closed.
const maxRuleScan = 8 << 20

var errRuleScan = errors.New("instruction files exceed the 8 MiB verification limit")

type scopedReader struct {
	root      *os.Root
	left      int64
	version   hash.Hash
	truncated bool
}

// read refuses aliases to protected files and to other projects.
func (r *scopedReader) read(rel string, limit int) ([]byte, error) {
	root := r.root
	rel = eligiblePrefix(rel)
	if !filepath.IsLocal(rel) {
		return nil, fs.ErrPermission
	}
	// A link inside the root can also alias a protected directory.
	for dir := filepath.Dir(rel); dir != "."; dir = filepath.Dir(dir) {
		info, err := root.Lstat(dir)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			return nil, fs.ErrNotExist
		}
	}
	info, err := root.Lstat(rel)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fs.ErrNotExist
	}
	if info.Size() > r.left {
		r.left = -1

		return nil, errRuleScan
	}
	f, err := root.OpenFile(rel, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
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
