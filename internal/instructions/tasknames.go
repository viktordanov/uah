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

// A task and a patch must name one directory topic even on volumes
// that ignore case or normalize Unicode. Only look up directories the
// bounded task walk already selected. Never resolve a task's symlinks.
type taskNames map[string]string

// RefreshTasks also writes back the stored spelling of each selected
// prefix. Pending tasks need these identities if a live clear has to
// carry an earlier rule while the directory is no longer readable.
func (s Scope) RefreshTasks(paths []string, delivered func(string) bool) ([]Rule, error) {
	names := taskNames{}
	rules, err := s.refresh(paths, nil, delivered, names)
	if len(names) != 0 {
		for i, path := range paths {
			paths[i] = names.spell(s.Root, path)
		}
	}

	return rules, err
}

func (names taskNames) spell(root, path string) string {
	original := path
	abs := filepath.IsAbs(path)
	if abs {
		rel, err := filepath.Rel(root, path)
		if err != nil || pathPrefix(path, false) == "" {
			return original
		}
		path = rel
	}
	if !filepath.IsLocal(path) || pathPrefix(path, false) == "" {
		return original
	}
	clean := filepath.Clean(path)
	var prefix, stored string
	depth := 0
	for part := range strings.SplitSeq(clean, string(filepath.Separator)) {
		depth++
		if depth > maxDirectories {
			break
		}
		prefix = filepath.Join(prefix, part)
		name, ok := names[prefix]
		if ok && name != "" {
			stored = name + clean[len(prefix):]
		}
	}
	if stored != "" {
		if abs {
			return filepath.Join(root, stored)
		}

		return stored
	}

	return original
}

func (s Scope) taskRules(root *os.Root, dirs []string, delivered func(string) bool, names taskNames) ([]Rule, error) {
	if names == nil {
		names = taskNames{}
	}
	reader := scopedReader{root: root}
	var failures []error
	var canonical []string
	var aliases []string
	for _, dir := range dirs {
		stored, err := reader.storedDir(dir, names)
		if err != nil {
			names[dir] = "" // do not inspect children of an unverified directory
			failures = append(failures, fmt.Errorf("check instruction directory %q: %w", dir, err))
			continue
		}
		canonical = append(canonical, stored)
		if stored != dir && delivered != nil && delivered(filepath.Join(s.Root, dir)) {
			aliases = append(aliases, dir)
		}
	}
	slices.Sort(canonical)
	rules, err := s.rules(root, slices.Compact(canonical))
	// A rename that changed only case can leave a previously delivered
	// topic behind. Retire that spelling only after a successful check.
	for _, alias := range aliases {
		current := filepath.Join(s.Root, names[alias])
		if slices.ContainsFunc(rules, func(r Rule) bool { return r.Directory == current }) {
			rules = append(rules, Rule{Directory: filepath.Join(s.Root, alias)})
		}
	}

	return rules, errors.Join(append(failures, err)...)
}

func (r *scopedReader) storedDir(rel string, names taskNames) (string, error) {
	if rel == "." {
		return rel, nil
	}
	parent, base := filepath.Dir(rel), filepath.Base(rel)
	if stored, ok := names[parent]; ok {
		if stored == "" {
			return "", fs.ErrPermission
		}
		parent = stored
	}
	dir, err := r.directory(parent)
	if errors.Is(err, fs.ErrNotExist) {
		return rel, nil
	}
	if err != nil {
		return "", err
	}
	if dir != r.root {
		defer dir.Close()
	}
	info, err := dir.Lstat(base)
	if errors.Is(err, fs.ErrNotExist) {
		return rel, nil
	}
	if err != nil {
		return "", err
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		return "", errRuleLink
	}
	if !info.IsDir() {
		return rel, nil
	}
	name, err := storedDirectoryName(dir, base, info)
	if err != nil {
		return "", err
	}
	stored := filepath.Join(parent, name)
	if !allowedPath(stored) {
		return "", fs.ErrPermission
	}
	if stored != rel {
		names[rel] = stored
	}

	return stored, nil
}

// Read the pinned parent in bounded batches. Lstat is relative to that
// same handle. A different case on a case-sensitive disk can denote a
// separate directory, so an equal-fold match alone is insufficient.
func storedDirectoryName(parent *os.Root, want string, info os.FileInfo) (string, error) {
	f, err := parent.Open(".")
	if err != nil {
		return "", err
	}
	defer f.Close()
	for {
		names, err := f.Readdirnames(256)
		for _, name := range names {
			if name == want {
				return name, nil
			}
			if !strings.EqualFold(name, want) && asciiName(name) && asciiName(want) {
				continue
			}
			entry, statErr := parent.Lstat(name)
			if statErr == nil && os.SameFile(info, entry) {
				return name, nil
			}
		}
		if errors.Is(err, io.EOF) {
			return "", fs.ErrInvalid
		}
		if err != nil {
			return "", err
		}
	}
}

func asciiName(name string) bool {
	for i := range len(name) {
		if name[i] >= utf8.RuneSelf {
			return false
		}
	}

	return true
}
