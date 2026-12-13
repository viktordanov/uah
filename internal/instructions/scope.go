package instructions

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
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
	Initial           *initialIncludes `json:",omitempty"`
	// Keep only the offsets and digest of the assembled prompt. This
	// startup metadata never goes to the patch job.
	startup startupBlocks
	// DisplayRoot affects generated project include labels only, never reads.
	DisplayRoot string      `json:",omitempty"`
	Aliases     []RootAlias `json:",omitempty"`
	// Identities survive transfer to an approved patch job.
	RootID         string `json:",omitempty"`
	WorkspaceID    string `json:",omitempty"`
	BoundWorkspace string `json:",omitempty"`
}

// RootAlias is a directory spelling resolved once at setup. Patches
// carry the same mapping so an approval never follows a changed link.
type RootAlias struct {
	Path, Root string
}

// Bind records both trusted directories before rule discovery. A new
// workspace supplied by the caller gets its own identity, but a second
// open of the same workspace must not authorize its replacement.
func (s Scope) Bind(workspace string) Scope {
	if s.Root != "" && s.RootID == "" {
		s.RootID = directoryIdentity(s.Root)
	}
	workspace = filepath.Clean(workspace)
	if s.BoundWorkspace != workspace || s.WorkspaceID == "" {
		s.BoundWorkspace = workspace
		s.WorkspaceID = directoryIdentity(workspace)
	}

	return s
}

// AtWorkspace narrows project discovery to the trusted workspace.
func (s Scope) AtWorkspace(path string) Scope {
	s.Root, s.RootID = path, s.WorkspaceID

	return s
}

const unavailableIdentity = "unavailable"

// MatchesWorkspace checks a current spelling without rebinding the scope.
// An unavailable identity, including on both sides, cannot establish a match.
func (s Scope) MatchesWorkspace(path string) bool {
	return s.WorkspaceID != "" && s.WorkspaceID != unavailableIdentity && s.WorkspaceID == directoryIdentity(path)
}

// Unknown identities fail closed. An empty field is reserved for an
// unbound, one-shot lookup.
func directoryIdentity(path string) string {
	info, err := os.Stat(path)
	if err != nil || !info.IsDir() || includeIdentity(info) == "" {
		return unavailableIdentity
	}

	return includeKey(includeIdentity(info))
}

func sameDirectory(root *os.Root, path, expected string) bool {
	info, err := root.Stat(path)

	return err == nil && info.IsDir() && includeIdentity(info) != "" && includeKey(includeIdentity(info)) == expected
}

// Check the opened directory itself, not a path that could have changed
// between a Stat and OpenRoot. All reads use the verified handle.
func (s Scope) openRoot() (*os.Root, error) {
	root, err := os.OpenRoot(s.Root)
	if err != nil {
		return nil, err
	}
	if s.RootID != "" && !sameDirectory(root, ".", s.RootID) {
		root.Close()

		return nil, errors.New("instruction root changed since setup")
	}

	return root, nil
}

// Rule applies only to Directory and its descendants. An empty File
// means the directory has no rules now (it may have had some earlier).
type Rule struct {
	Directory, File, Text string
	Truncated             bool
	CutInclude            string // included file affected by the outer display limit
	// Version tracks the file and loaded includes independently of the display budget.
	Version string
}

// ForWorkspace refreshes the same chain that was trusted at startup.
// Only setup can choose the workspace. A protected component of that
// exact chain does not turn a selected instruction file into a deletion.
func (s Scope) ForWorkspace(workspace string) ([]Rule, error) {
	rel, err := filepath.Rel(s.Root, workspace)
	if err != nil || !filepath.IsLocal(rel) || pathPrefix(workspace, false) == "" {
		return nil, fs.ErrPermission
	}
	dirs := []string{"."}
	for dir := rel; dir != "."; dir = filepath.Dir(dir) {
		if len(dirs) >= maxDirectories {
			return nil, errTooManyDirs
		}
		dirs = append(dirs, dir)
	}
	slices.Reverse(dirs[1:])
	root, err := s.openRoot()
	if err != nil {
		return nil, fmt.Errorf("open instruction root: %w", err)
	}
	defer root.Close()

	if s.WorkspaceID != "" && !sameDirectory(root, rel, s.WorkspaceID) {
		return nil, errors.New("instruction workspace changed since setup")
	}

	return s.projectRules(root, dirs, rel)
}

// ForPaths looks only along ancestors below the workspace. A task may
// name a new file, so a missing suffix still has existing ancestors.
func (s Scope) ForPaths(paths []string) ([]Rule, error) {
	if len(paths) == 0 {
		return nil, nil
	}
	root, err := s.openRoot()
	if err != nil {
		return nil, fmt.Errorf("open instruction root: %w", err)
	}
	defer root.Close()
	dirs, err := s.ancestors(root, paths, nil, nil)
	if err != nil {
		return nil, err
	}

	rules, err := s.taskRules(root, dirs, nil, nil, nil)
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
	root, err := s.openRoot()
	if err != nil {
		return nil, fmt.Errorf("open instruction root: %w", err)
	}
	defer root.Close()
	rules, err := s.rules(root, dirs, nil)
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
	return s.RefreshDelivered(paths, known, nil)
}

// RefreshDelivered also checks missing ancestors whose old rules may
// still be visible after eviction. The predicate matches directory names
// without filesystem access. Each match counts toward the path limit.
func (s Scope) RefreshDelivered(paths, known []string, delivered func(string) bool) ([]Rule, error) {
	return s.refresh(paths, known, delivered, nil, nil)
}

func (s Scope) refresh(paths, known []string, delivered func(string) bool, names taskNames, checked map[string]bool) ([]Rule, error) {
	if len(paths) == 0 && len(known) == 0 {
		return nil, nil
	}
	if len(known) > maxDirectories {
		return nil, errTooManyDirs
	}
	root, err := s.openRoot()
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
	dirs, walkErr := s.ancestors(root, slices.Concat(known, paths), retained, delivered)
	for dir := range retained {
		dirs = append(dirs, dir)
	}
	slices.Sort(dirs)

	rules, readErr := s.taskRules(root, dirs, delivered, names, checked)

	return rules, errors.Join(walkErr, readErr)
}

func (s Scope) textLimit() int {
	if s.MaxBytes <= 0 || s.MaxBytes > DefaultMaxBytes {
		return DefaultMaxBytes
	}

	return s.MaxBytes
}

func (s Scope) rules(root *os.Root, dirs []string, checked map[string]bool) ([]Rule, error) {
	limit := s.textLimit()
	reader := &scopedReader{root: root, aliases: s.Aliases, left: maxRuleScan}
	perFile := limit
	var rules []Rule
	var failures []error
	for _, dir := range dirs {
		rule, err := s.rule(reader, dir, perFile, limit)
		if checked != nil {
			checked[filepath.Join(s.Root, dir)] = err == nil
		}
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

func (s Scope) ancestors(root *os.Root, paths []string, retained map[string]bool, delivered func(string) bool) ([]string, error) {
	seen := map[string]bool{}
	var dirs []string
	var failures []error
	for _, path := range paths {
		if filepath.IsAbs(path) {
			if pathPrefix(path, false) == "" {
				continue
			}
			rel, err := filepath.Rel(s.Root, path)
			if err != nil {
				continue
			}
			path = rel
		}
		err := addAncestors(root, eligiblePrefix(path), seen, retained, &dirs, delivered)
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

// A false entry in seen is a previously delivered scope whose path is
// now missing or blocked by a non-directory. Never look below it, even
// on another mention. The pinned reader will distinguish an absence
// from an unverifiable link before producing a removal.
func addAncestors(root *os.Root, rel string, seen, retained map[string]bool, dirs *[]string, delivered func(string) bool) error {
	if !filepath.IsLocal(rel) {
		return nil
	}
	dir, stopped := ".", false
	depth := 0
	for part := range strings.SplitSeq(filepath.Clean(rel), string(filepath.Separator)) {
		dir = filepath.Join(dir, part)
		depth++
		if exists, checked := seen[dir]; checked {
			stopped = stopped || !exists
			continue
		}
		if dir == "." {
			continue
		}
		if !stopped {
			exists, err := instructionDirectory(root, dir)
			if err != nil {
				return err
			}
			stopped = !exists
		}
		if stopped {
			if delivered == nil || depth > maxDirectories {
				break
			}
			if !delivered(filepath.Join(root.Name(), dir)) {
				continue
			}
		}
		seen[dir] = !stopped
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

func instructionDirectory(root *os.Root, dir string) (bool, error) {
	info, err := root.Lstat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("check instruction directory %q: %w", dir, err)
	}

	return info.IsDir(), nil
}

// Project files own their sections even when an earlier rule names a
// later one. Select them all first, then expand with one include budget,
// just as Assemble does. No project reference reopens a selected file.
func (s Scope) projectRules(root *os.Root, dirs []string, workspace string) ([]Rule, error) {
	x := newIncluder(nil)
	x.scoped = &scopedReader{root: root, aliases: s.Aliases, left: maxRuleScan, workspace: workspace}
	x.displayRoot = s.DisplayRoot
	if s.Initial != nil {
		x.initial = s.Initial
		x.room = min(max(s.Initial.Room, 0), MaxIncludeBytes)
	}
	limit := s.textLimit()
	files := make([]selectedRule, 0, len(dirs))
	for _, dir := range dirs {
		f, err := s.selectRule(x.scoped, dir, limit)
		if err != nil {
			return nil, err
		}
		if f.File != "" {
			f.own(x, s.Root)
		}
		files = append(files, f)
	}
	rules := make([]Rule, 0, len(files))
	for _, f := range files {
		rule, err := f.expand(x, limit)
		if err != nil {
			return nil, err
		}
		limit -= len(rule.Text)
		rules = append(rules, rule)
	}

	return rules, nil
}

// A nested rule can be selected on its own by a later task or patch.
// Its includes and version must not depend on other selected paths.
func (s Scope) rule(reader *scopedReader, dir string, perFile, limit int) (Rule, error) {
	f, err := s.selectRule(reader, dir, perFile)
	if err != nil {
		return Rule{}, err
	}
	if f.File == "" {
		return f.Rule, nil
	}
	x := newIncluder(nil)
	x.scoped = reader
	// Nested rules start with their own full budget and expansion set.
	// Only the startup user's file remains reserved by path and identity.
	if initial := s.Initial; initial != nil {
		x.initial = &initialIncludes{Owner: initial.Owner, OwnerID: initial.OwnerID}
	}
	f.own(x, s.Root)

	return f.expand(x, limit)
}

type selectedRule struct {
	Rule

	source   hash.Hash
	hidden   []string
	linked   string
	identity string
}

func (s Scope) selectRule(reader *scopedReader, dir string, perFile int) (selectedRule, error) {
	reader.version = sha256.New()
	reader.truncated = false
	var f selectedRule
	f.Directory = filepath.Join(s.Root, dir)
	for _, name := range append([]string{"AGENTS.override.md", "AGENTS.md"}, s.FallbackFilenames...) {
		if name == "" || name == "." || !allowedPath(name) || strings.ContainsAny(name, `/\`) {
			continue
		}
		path := filepath.Join(dir, name)
		src, err := reader.read(path, perFile, true, nil)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return selectedRule{}, fmt.Errorf("read instructions from %q: %w", path, err)
		}
		if len(src.data) == 0 {
			continue
		}
		f.File = filepath.Join(s.Root, path)
		f.Text = strings.TrimSpace(instructionPrefix(string(src.data), perFile))
		f.hidden = src.hidden
		f.Truncated, f.source, f.linked, f.identity = reader.truncated, reader.version, reader.linked, reader.identity

		break
	}

	return f, nil
}

func (f selectedRule) own(x *includer, root string) {
	x.own[f.File] = true
	x.rememberFile(f.File, f.identity)
	if f.linked != "" {
		x.own[filepath.Join(root, f.linked)] = true
	}
}

func (f selectedRule) expand(x *includer, limit int) (Rule, error) {
	if f.Text == "" && !f.Truncated {
		return Rule{Directory: f.Directory}, nil
	}
	reader := x.scoped
	reader.version, reader.truncated = f.source, f.Truncated
	x.verified = nil // each selected source has its own version
	var err error
	f.Text, _, err = x.expand(f.Text, f.File, 0)
	if err == nil {
		err = x.verifyHidden(f.hidden, f.File, 0)
	}
	if err != nil {
		return Rule{}, fmt.Errorf("read instructions from %q: %w", f.File, err)
	}
	fmt.Fprintf(reader.version, "%s\x00%s", f.File, f.Text)
	f.Version = hex.EncodeToString(reader.version.Sum(nil)[:12])
	f.Truncated = reader.truncated || len(f.Text) > limit
	if len(f.Text) > limit {
		f.Text = cutAt(f.Text, limit)
		f.CutInclude = x.cutInclude(len(f.Text))
	}

	return f.Rule, nil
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
