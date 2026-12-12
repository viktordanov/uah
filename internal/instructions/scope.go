package instructions

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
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
	dirs, err := s.ancestors(root, paths, includeRoot, nil)
	if err != nil {
		return nil, err
	}

	rules, err := s.rules(root, dirs)
	if err != nil {
		return nil, err
	}

	return rules, nil
}

// ForPatch checks the ancestors of the resolved file targets, including
// missing directories. An empty rule for one of them can supersede an
// instruction the model saw before the directory disappeared.
func (s Scope) ForPatch(targets []string) ([]Rule, error) {
	seen := map[string]bool{}
	var dirs []string
	for _, path := range targets {
		rel, err := filepath.Rel(s.Root, path)
		if err != nil || !filepath.IsLocal(rel) {
			continue
		}
		dir := eligiblePrefix(filepath.Dir(rel))
		for dir != "" && dir != "." && !seen[dir] {
			if len(dirs) >= maxDirectories {
				return nil, errTooManyDirs
			}
			seen[dir] = true
			dirs = append(dirs, dir)
			dir = filepath.Dir(dir)
		}
	}
	if len(dirs) == 0 {
		return nil, nil
	}
	slices.Sort(dirs)
	root, err := os.OpenRoot(s.Root)
	if err != nil {
		return nil, fmt.Errorf("open instruction root: %w", err)
	}
	defer root.Close()
	rules, err := s.rules(root, dirs)
	if err != nil {
		return nil, err
	}

	return rules, nil
}

const maxDirectories = 128

var errTooManyDirs = errors.New("too many directories to check for instructions; use fewer paths")

// Refresh follows recent task paths and the parents of retained scopes,
// including rules first seen in a patch refusal. It also checks retained
// directories directly. The separate cap keeps a deep path from
// crowding a known rule out. A vanished directory produces an empty rule.
// Both sets share the same source and display budgets. A read failure
// leaves the affected directory out of the result, never marking it
// deleted. Callers should apply successful rules and report the error.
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
	retained := make(map[string]bool, len(known))
	for _, path := range known {
		dir, err := filepath.Rel(s.Root, path)
		if err == nil && dir != "." && filepath.IsLocal(dir) && allowedPath(dir) {
			retained[dir] = true
		}
	}
	dirs, walkErr := s.ancestors(root, slices.Concat(known, paths), false, retained)
	for dir := range retained {
		dirs = append(dirs, dir)
	}
	slices.Sort(dirs)

	rules, readErr := s.rules(root, dirs)

	return rules, errors.Join(walkErr, readErr)
}

func (s Scope) rules(root *os.Root, dirs []string) ([]Rule, error) {
	limit := s.MaxBytes
	if limit <= 0 || limit > DefaultMaxBytes {
		limit = DefaultMaxBytes
	}
	reader := &scopedReader{root: root, left: maxRuleScan, version: sha256.New()}
	perFile := limit
	var rules []Rule
	var failures []error
	for _, dir := range dirs {
		rule, err := s.rule(reader, dir, perFile, limit)
		if err != nil {
			failures = append(failures, err)
			if reader.left < 0 {
				break
			}

			continue
		}
		limit -= len(rule.Text)
		rules = append(rules, rule)
	}

	return rules, errors.Join(failures...)
}

func (s Scope) ancestors(root *os.Root, paths []string, includeRoot bool, retained map[string]bool) ([]string, error) {
	seen := map[string]bool{}
	var dirs []string
	if includeRoot {
		dirs = append(dirs, ".")
		seen["."] = true
	}
	var failures []error
	for _, path := range paths {
		if filepath.IsAbs(path) {
			rel, err := filepath.Rel(s.Root, path)
			if err != nil {
				continue
			}
			path = rel
		}
		err := addAncestors(root, eligiblePrefix(path), seen, retained, &dirs)
		switch {
		case err == nil:
		case retained == nil:
			return nil, err
		case errors.Is(err, errTooManyDirs):
			return dirs, errors.Join(append(failures, err)...)
		case !errors.Is(err, syscall.ENAMETOOLONG):
			failures = append(failures, err)
		}
	}
	slices.Sort(dirs) // a parent precedes its children even for a move

	return dirs, errors.Join(failures...)
}

func addAncestors(root *os.Root, rel string, seen, retained map[string]bool, dirs *[]string) error {
	if !filepath.IsLocal(rel) {
		return nil
	}
	dir := "."
	for part := range strings.SplitSeq(filepath.Clean(rel), string(filepath.Separator)) {
		dir = filepath.Join(dir, part)
		if dir == "." || seen[dir] {
			continue
		}
		info, err := root.Lstat(dir)
		if errors.Is(err, fs.ErrNotExist) {
			break
		}
		if err != nil {
			return fmt.Errorf("check instruction directory %q: %w", dir, err)
		}
		if !info.IsDir() {
			break // regular file or symlink
		}
		seen[dir] = true
		if retained[dir] {
			continue
		}
		if len(*dirs) >= maxDirectories {
			return errTooManyDirs
		}
		*dirs = append(*dirs, dir)
	}

	return nil
}

func (s Scope) rule(reader *scopedReader, dir string, perFile, limit int) (Rule, error) {
	reader.version.Reset()
	reader.truncated = false
	reader.exceeded = false
	rule := Rule{Directory: filepath.Join(s.Root, dir)}
	for _, name := range append([]string{"AGENTS.override.md", "AGENTS.md"}, s.FallbackFilenames...) {
		if name == "" || name == "." || !allowedPath(name) || strings.ContainsAny(name, `/\`) {
			continue
		}
		path := filepath.Join(dir, name)
		data, err := reader.read(path, perFile, true)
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
		if reader.left < 0 || reader.exceeded {
			return Rule{}, fmt.Errorf("read instructions from %q: %w", path, errRuleScan)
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
