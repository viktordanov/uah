package instructions

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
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
	walkErr := reader.spellDirs(dirs, names)
	var canonical, aliases []string
	for _, dir := range dirs {
		stored, changed := names[dir]
		if !changed {
			stored = dir
		}
		if stored == "" {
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

	return rules, errors.Join(walkErr, err)
}

// Visit parents before their children and group aliases of the same
// parent together. Even a task naming 128 siblings scans it only once.
func (r *scopedReader) spellDirs(dirs []string, names taskNames) error {
	levels := map[int][]string{}
	for _, dir := range dirs {
		depth := strings.Count(dir, string(filepath.Separator))
		levels[depth] = append(levels[depth], dir)
	}
	var failures []error
	for _, level := range slices.Sorted(maps.Keys(levels)) {
		children := map[string][]string{}
		for _, dir := range levels[level] {
			parent := filepath.Dir(dir)
			if stored, ok := names[parent]; ok {
				parent = stored
			}
			if parent == "" {
				names[dir] = "" // never inspect descendants of a failed lookup
				continue
			}
			children[parent] = append(children[parent], dir)
		}
		for _, parent := range slices.Sorted(maps.Keys(children)) {
			if err := r.spellChildren(parent, children[parent], names); err != nil {
				failures = append(failures, fmt.Errorf("check directories under %q: %w", parent, err))
			}
		}
	}

	return errors.Join(failures...)
}

type requestedDir struct {
	rel  string
	info os.FileInfo
}

func (r *scopedReader) spellChildren(parent string, dirs []string, names taskNames) error {
	dir, err := r.directory(parent)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		for _, rel := range dirs {
			names[rel] = ""
		}

		return err
	}
	if dir != r.root {
		defer dir.Close()
	}
	var pending []requestedDir
	var failures []error
	for _, rel := range dirs {
		info, err := dir.Lstat(filepath.Base(rel))
		switch {
		case errors.Is(err, fs.ErrNotExist):
			continue
		case err != nil:
			failures = append(failures, err)
		case info.Mode()&fs.ModeSymlink != 0:
			failures = append(failures, errRuleLink)
		case !info.IsDir():
			continue
		default:
			pending = append(pending, requestedDir{rel, info})
		}
		names[rel] = "" // no rules or removals until the identity matches
	}
	if len(pending) > 0 {
		failures = append(failures, matchDirectories(dir, parent, pending, names))
	}

	return errors.Join(failures...)
}

// Read the pinned parent in bounded batches. Filter ASCII candidates
// first. Case folding is not proof of identity, and a Unicode alias
// may have a different normalization from its stored spelling.
func matchDirectories(dir *os.Root, parent string, want []requestedDir, names taskNames) error {
	f, err := dir.Open(".")
	if err != nil {
		return err
	}
	defer f.Close()
	ascii := map[string]bool{}
	unicode := false
	for _, d := range want {
		base := filepath.Base(d.rel)
		if asciiName(base) {
			ascii[strings.ToLower(base)] = true
		} else {
			unicode = true
		}
	}
	for {
		list, err := f.Readdirnames(256)
		for _, name := range list {
			if !unicode && asciiName(name) && !ascii[strings.ToLower(name)] {
				continue
			}
			entry, statErr := dir.Lstat(name)
			if statErr != nil || !entry.IsDir() {
				continue
			}
			stored := filepath.Join(parent, name)
			if !allowedPath(stored) {
				continue
			}
			want = slices.DeleteFunc(want, func(d requestedDir) bool {
				if !os.SameFile(d.info, entry) {
					return false
				}
				if stored == d.rel {
					delete(names, d.rel)
				} else {
					names[d.rel] = stored
				}

				return true
			})
			if len(want) == 0 {
				return nil
			}
		}
		if errors.Is(err, io.EOF) {
			return fs.ErrInvalid
		}
		if err != nil {
			return err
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
