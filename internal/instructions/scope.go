package instructions

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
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
	dirs, err := s.ancestors(root, paths, includeRoot)
	if err != nil {
		return nil, err
	}
	limit := s.MaxBytes
	if limit <= 0 || limit > DefaultMaxBytes {
		limit = DefaultMaxBytes
	}
	var rules []Rule
	for _, dir := range dirs {
		rule, err := s.rule(root, dir, limit)
		if err != nil {
			return nil, err
		}
		limit -= len(rule.Text)
		rules = append(rules, rule)
	}

	return rules, nil
}

func (s Scope) ancestors(root *os.Root, paths []string, includeRoot bool) ([]string, error) {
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
		if !filepath.IsLocal(rel) || !allowedPath(rel) {
			continue
		}
		dir := "."
		for part := range strings.SplitSeq(filepath.Clean(rel), string(filepath.Separator)) {
			dir = filepath.Join(dir, part)
			if dir == "." || seen[dir] {
				continue
			}
			if len(dirs) >= 128 {
				return nil, errors.New("too many directories to check for instructions; use fewer paths")
			}
			info, err := root.Lstat(dir)
			if errors.Is(err, fs.ErrNotExist) {
				break
			}
			if err != nil {
				return nil, fmt.Errorf("check instruction directory %q: %w", dir, err)
			}
			if !info.IsDir() {
				break // regular file or symlink
			}
			seen[dir] = true
			dirs = append(dirs, dir)
		}
	}
	slices.Sort(dirs) // a parent precedes its children even for a move

	return dirs, nil
}

func (s Scope) rule(root *os.Root, dir string, limit int) (Rule, error) {
	rule := Rule{Directory: filepath.Join(s.Root, dir)}
	for _, name := range append([]string{"AGENTS.override.md", "AGENTS.md"}, s.FallbackFilenames...) {
		if name == "" || name == "." || !allowedPath(name) || strings.ContainsAny(name, `/\`) {
			continue
		}
		path := filepath.Join(dir, name)
		data, err := readScoped(root, path, limit)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return Rule{}, fmt.Errorf("read instructions from %q: %w", path, err)
		}
		if len(data) == 0 {
			continue
		}
		if len(data) <= limit && len(strings.TrimSpace(string(data))) == 0 {
			break
		}
		x := newIncluder(nil)
		x.root = root
		rule.File = filepath.Join(s.Root, path)
		x.own[rule.File] = true
		if len(data) > limit {
			rule.Truncated = true
			data = []byte(cutAt(string(data), limit))
		}
		rule.Text, _ = x.expand(strings.TrimSpace(string(data)), rule.File, 0)
		if len(rule.Text) > limit {
			rule.Truncated = true
			rule.Text = cutAt(rule.Text, limit)
		}

		break
	}

	return rule, nil
}

// readScoped reads one bounded regular file. A directory cannot use a
// symlink or an @ include to import rules from outside the root.
func readScoped(root *os.Root, rel string, limit int) ([]byte, error) {
	if !filepath.IsLocal(rel) || !allowedPath(rel) {
		return nil, fs.ErrPermission
	}
	// A link inside the root can also alias a protected directory.
	for dir := filepath.Dir(rel); dir != "."; dir = filepath.Dir(dir) {
		info, err := root.Lstat(dir)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			return nil, fs.ErrPermission
		}
	}
	info, err := root.Lstat(rel)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fs.ErrNotExist
	}
	f, err := root.Open(rel)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	data, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if err != nil {
		return nil, err
	}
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
