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
	"syscall"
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
	return s.RefreshKnownTasks(paths, nil, delivered, nil)
}

// RefreshKnownTasks includes retained directories in the same bounded
// walk. Return proved task spellings even if a rule file was unreadable.
// The caller owns paths. The retained directory list stays unchanged.
// Share checked only within one submission. It records absolute directories
// whose files were checked, true for success and false for uncertainty.
// Keep walking their ancestors and children, but read each scope once.
func (s Scope) RefreshKnownTasks(paths, known []string, delivered func(string) bool, checked map[string]bool) ([]Rule, error) {
	names := taskNames{}
	rules, err := s.refresh(paths, known, delivered, names, checked)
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

func (s Scope) taskRules(root *os.Root, dirs []string, delivered func(string) bool, names taskNames, checked map[string]bool) ([]Rule, error) {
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
		// Resolve spelling before checking coverage. Different directories
		// sharing one hard-linked file are still separate rule scopes.
		if _, read := checked[filepath.Join(s.Root, stored)]; !read {
			canonical = append(canonical, stored)
		}
		if stored != dir && delivered != nil {
			alias := filepath.Join(s.Root, dir)
			if _, read := checked[alias]; !read && delivered(alias) {
				aliases = append(aliases, dir)
			}
		}
	}
	slices.Sort(canonical)
	rules, err := s.rules(root, slices.Compact(canonical), checked)
	// A rename that changed only case can leave a previously delivered
	// topic behind. Retire that spelling only after a successful check.
	for _, alias := range aliases {
		current := filepath.Join(s.Root, names[alias])
		if checked[current] || slices.ContainsFunc(rules, func(r Rule) bool { return r.Directory == current }) {
			dir := filepath.Join(s.Root, alias)
			rules = append(rules, Rule{Directory: dir})
			if checked != nil {
				checked[dir] = true
			}
		}
	}

	return rules, errors.Join(walkErr, err)
}

// Visit parents before their children and group aliases of the same
// parent together. Even a task naming 128 siblings scans it only once.
func (r *scopedReader) spellDirs(dirs []string, names taskNames) error {
	budget := namingBudget{entries: 4096, stats: 256}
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
			if err := r.spellChildren(parent, children[parent], names, &budget); err != nil {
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

func (r *scopedReader) spellChildren(parent string, dirs []string, names taskNames, budget *namingBudget) error {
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
			d := requestedDir{rel, info}
			if name := d.direct(dir); name != "" && names.match(d, parent, name) {
				continue
			}
			pending = append(pending, d)
		}
		names[rel] = "" // no rules or removals until the identity matches
	}
	if len(pending) > 0 {
		failures = append(failures, budget.matchDirectories(dir, parent, pending, names))
	}

	return errors.Join(failures...)
}

// Ask for the stored basename through a no-follow handle first. The
// kernel's path is never used for a read. Recheck just the basename
// against the same pinned parent and the original directory identity.
func (d requestedDir) direct(dir *os.Root) string {
	f, err := dir.OpenFile(filepath.Base(d.rel), os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return ""
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(opened, d.info) {
		return ""
	}
	path := openedPath(f)
	name := filepath.Base(path)
	if !filepath.IsAbs(path) || name == "." || name == ".." || !allowedPath(name) || !filepath.IsLocal(name) {
		return ""
	}
	entry, err := dir.Lstat(name)
	if err != nil || !os.SameFile(entry, d.info) {
		return ""
	}

	return name
}

// A missing descriptor path (for example without procfs) may need a
// listing. Share these limits across every parent in one lookup.
type namingBudget struct{ entries, stats int }

var errDirectoryBudget = errors.New("directory spelling lookup exceeded its scan limit")

func (names taskNames) match(d requestedDir, parent, base string) bool {
	stored := filepath.Join(parent, base)
	if !allowedPath(stored) {
		return false
	}
	if stored == d.rel {
		delete(names, d.rel)
	} else {
		names[d.rel] = stored
	}

	return true
}

// Read the pinned parent in bounded batches. Filter ASCII candidates
// first. Case folding is not proof of identity, and a Unicode alias
// may have a different normalization from its stored spelling.
func (b *namingBudget) matchDirectories(dir *os.Root, parent string, want []requestedDir, names taskNames) error {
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
		if b.entries == 0 {
			return errDirectoryBudget
		}
		list, err := f.Readdirnames(min(256, b.entries))
		b.entries -= len(list)
		for _, name := range list {
			if !unicode && asciiName(name) && !ascii[strings.ToLower(name)] {
				continue
			}
			if b.stats == 0 {
				return errDirectoryBudget
			}
			b.stats--
			entry, statErr := dir.Lstat(name)
			if statErr != nil || !entry.IsDir() {
				continue
			}
			want = slices.DeleteFunc(want, func(d requestedDir) bool {
				return os.SameFile(d.info, entry) && names.match(d, parent, name)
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
