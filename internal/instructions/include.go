package instructions

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unicode/utf8"
)

// Include limits: how deep includes may nest, and the bytes all the files
// included into one system prompt may add.
const (
	MaxIncludeDepth = 5
	MaxIncludeBytes = 16 << 10
)

// includer expands the @ lines of instruction files, as Claude Code expands
// a CLAUDE.md's imports: a line that is only "@path" becomes the named
// file's text, in place. A relative path is resolved against the including
// file's directory, and "~/" against the home directory. Expand a file
// with relative references once per parent. Startup notes unreadable files in
// place. A scoped refresh must verify every file it tries to expand.
type includer struct {
	// scoped confines changing and nested project references and tracks their versions.
	scoped      *scopedReader
	initial     *initialIncludes
	displayRoot string
	// own are the instruction files themselves, which are never included.
	own map[string]bool
	// seen holds the depth of each displayed expansion, starting at one.
	seen map[string]int
	// verified tracks verification-only visits within the current rule.
	verified map[string]int
	// First path to each physical file or directory-specific expansion.
	// Selected rules own their file across all directories.
	files map[string]string
	spans []includeSpan // positions within one expansion
	// room is what is left of MaxIncludeBytes.
	room int
}

// Patch checks carry the scope in the job. Keep only the remaining
// budget and path hashes, never the user's files or their names.
type initialIncludes struct {
	Owner   string
	OwnerID string `json:",omitempty"`
	Seen    map[string]bool
	Room    int
}

func includeKey(path string) string {
	digest := sha256.Sum256([]byte(path))

	return hex.EncodeToString(digest[:])
}

func (x *includer) initialIncludes(root, workspace, path string, visible int) *initialIncludes {
	root = canonical(root)
	relWorkspace, err := filepath.Rel(root, canonical(workspace))
	if err != nil || !filepath.IsLocal(relWorkspace) {
		relWorkspace = ""
	}
	// A project cannot query whether the user loaded an external path.
	localKey := func(name string) string {
		rel, err := filepath.Rel(root, name)
		if err != nil || !filepath.IsLocal(rel) || !allowedPath(belowWorkspace(relWorkspace, rel)) {
			return ""
		}

		return includeKey(name)
	}
	state := &initialIncludes{Owner: localKey(canonical(path)), Room: x.room, Seen: map[string]bool{}}
	// The startup cap may have cut through or before an include. Refund
	// its own cost separately from nested includes that reached the model.
	for _, span := range x.spans {
		if span.end > visible {
			state.Room += span.cost
			continue
		}
		if span.key == "" {
			continue
		}
		if sum := localKey(span.key); sum != "" {
			state.Seen[sum] = true
		}
	}
	for id, name := range x.files {
		sum := localKey(name)
		if sum == "" {
			continue
		}
		if sum == state.Owner {
			state.OwnerID = includeKey(id)
		} else if state.Seen[sum] {
			state.Seen[includeKey(id)] = true
		}
	}
	if state.Owner == "" && len(state.Seen) == 0 && state.Room == MaxIncludeBytes {
		return nil
	}

	return state
}

func newIncluder(files []File) *includer {
	x := &includer{own: map[string]bool{}, seen: map[string]int{}, files: map[string]string{}, room: MaxIncludeBytes}
	for _, f := range files {
		name := canonical(f.Path)
		x.own[name] = true
		x.rememberFile(name, startupIdentity(name))
	}

	return x
}

// Distinguish filesystem identities without guessing a case or Unicode
// normalization rule. The ID is only a comparison key, never a path.
func includeIdentity(info fs.FileInfo) string {
	if info != nil {
		if st, ok := info.Sys().(*syscall.Stat_t); ok {
			return fmt.Sprintf("\x00%d:%d", st.Dev, st.Ino)
		}
	}

	return ""
}

func startupIdentity(path string) string {
	info, _ := os.Stat(path)
	return includeIdentity(info)
}

// A hard-linked guide can resolve the same @ line to different files.
// Aliases within one physical directory still share the whole expansion.
type includeIDs struct {
	file, local string
}

func expansionIDs(file, parent string) includeIDs {
	ids := includeIDs{file: file}
	if file != "" && parent != "" {
		ids.local = file + parent
	}

	return ids
}

func (ids includeIDs) expansion(body string) string {
	var fence includeFence
	for line := range strings.SplitSeq(body, "\n") {
		line = strings.TrimSpace(line)
		if fence.skip(line) {
			continue
		}
		if ref, ok := includeRef(line); ok && !filepath.IsAbs(ref) && !strings.HasPrefix(ref, "~/") {
			return ids.local
		}
	}

	return ids.file
}

func (x *includer) rememberFile(name, id string) {
	if id != "" && x.files[id] == "" {
		x.files[id] = name
	}
}

// expand returns text with its @ lines expanded, and the files it
// included, in order. path is the file text came from; depth is how deep
// text is nested, 0 for an instruction file. A scoped verification failure
// invalidates the whole rule, even when it came from a nested include.
func (x *includer) expand(text, path string, depth int) (string, []string, error) {
	x.spans = x.spans[:0]

	return x.expandAt(text, path, depth, 0)
}

// Use real expansion boundaries. A file can contain text that looks
// just like an include header or footer.
type includeSpan struct {
	name, key        string
	start, end, cost int
}

// At a display cut, prefer the innermost open include. If the cut
// precedes every remaining include, identify the first omitted one.
func (x *includer) cutInclude(at int) string {
	var name string
	for _, span := range x.spans {
		if at >= span.end {
			continue
		}
		if span.start > at {
			if name == "" {
				return span.name
			}
			break
		}
		name = span.name
	}

	return name
}

func (x *includer) expandAt(text, path string, depth, at int) (string, []string, error) {
	lines := strings.Split(text, "\n")
	var included []string
	var fence includeFence
	for i, line := range lines {
		if i > 0 {
			at += len(lines[i-1]) + 1
		}
		trimmed := strings.TrimSpace(line)
		if fence.skip(trimmed) {
			continue
		}
		ref, ok := includeRef(trimmed)
		if !ok {
			continue
		}
		target, err := x.resolve(filepath.Dir(path), ref)
		if err != nil {
			return "", nil, fmt.Errorf("cannot verify include %q: %w", ref, err)
		}
		var files []string
		lines[i], files, err = x.include(ref, target, depth+1, at)
		if err != nil {
			return "", nil, fmt.Errorf("cannot verify include %q: %w", ref, err)
		}
		included = append(included, files...)
	}

	return strings.Join(lines, "\n"), included, nil
}

// Only leading ./ and ../ may be removed from a scoped reference. A
// missing or linked component followed by .. must never name a different
// file. Check the original spelling even for an already included path.
func (x *includer) resolve(dir, ref string) (string, error) {
	if x.scoped == nil {
		return resolveInclude(dir, ref), nil
	}
	if len(ref) > maxPathBytes {
		return "", fs.ErrInvalid
	}
	root := filepath.Clean(x.scoped.root.Name())
	if !filepath.IsAbs(ref) {
		for strings.HasPrefix(ref, "./") || strings.HasPrefix(ref, "../") {
			var part string
			part, ref, _ = strings.Cut(ref, "/")
			if part == ".." {
				if dir == root {
					return "", fs.ErrPermission
				}
				dir = filepath.Dir(dir)
			}
		}
		if filepath.IsAbs(ref) || strings.HasPrefix(ref, "~/") {
			return "", fs.ErrPermission
		}
	}
	// Reject traversal before Rel can clean it. A protected ancestor of
	// the trusted root does not restrict references inside the checkout.
	if ref == "." || filepath.Clean(ref) != ref {
		return "", errors.New("invalid or protected instruction path")
	}
	var target string
	if !filepath.IsAbs(ref) {
		target = filepath.Join(dir, ref)
	} else {
		target = x.scoped.absoluteTarget(ref)
	}
	rel, err := filepath.Rel(root, target)
	if err != nil || rel == "." || !filepath.IsLocal(rel) {
		return "", fs.ErrPermission
	}
	if !x.scoped.allowed(rel, false) {
		return "", errors.New("invalid or protected instruction path")
	}

	return target, nil
}

// Translate only a known setup prefix, most specific first. Never
// stat the alias or resolve links supplied by an instruction file.
// The translated target is still checked below the current scope.
func (r *scopedReader) absoluteTarget(ref string) string {
	for _, alias := range r.aliases {
		if rel, err := filepath.Rel(alias.Path, ref); err == nil && filepath.IsLocal(rel) {
			return filepath.Join(alias.Root, rel)
		}
	}

	return ref
}

// Render a reference as setup saw it. The canonical
// target still owns the read, checks, include key and recursion.
func (x *includer) label(ref, target string) string {
	if filepath.IsAbs(ref) {
		return ref
	}
	if x.scoped != nil && x.displayRoot != "" {
		if rel, err := filepath.Rel(x.scoped.root.Name(), target); err == nil && filepath.IsLocal(rel) {
			return filepath.Join(x.displayRoot, rel)
		}
	}

	return target
}

// lookupKeys keeps a startup link's directory for nested references.
// Selected files always own their section. Scoped includes reject links.
func (x *includer) lookupKeys(target string) (local, resolved string) {
	if x.scoped != nil {
		return target, target
	}
	resolved = canonical(target)
	if resolved == target || x.own[resolved] {
		return resolved, resolved
	}

	parent := canonical(filepath.Dir(target))
	if parent == filepath.Dir(resolved) {
		return resolved, resolved
	}

	return filepath.Join(parent, filepath.Base(target)), resolved
}

// include is the text that replaces the @ line ref, which names target.
func (x *includer) include(ref, target string, depth, at int) (string, []string, error) {
	key, resolved := x.lookupKeys(target)
	shown := x.label(ref, target)
	if note := x.duplicate(ref, shown, key, includeIDs{}); note != "" {
		return note, nil, x.verifyDuplicate(target, includeIDs{}, depth)
	}
	if depth > MaxIncludeDepth {
		return fmt.Sprintf("@%s (not included: includes nest deeper than %d; read %s if you need it)", ref, MaxIncludeDepth, shown), nil, nil
	}
	if x.scoped != nil {
		if err := x.scoped.countInclude(); err != nil {
			return "", nil, err
		}
	}
	if x.room <= 0 {
		if x.scoped != nil {
			if err := x.verifyOnly(target, depth); err != nil {
				return "", nil, err
			}
		}

		return fmt.Sprintf("@%s (not included: the included files passed %d bytes; read %s when you need it)", ref, MaxIncludeBytes, shown), nil, nil
	}
	var id includeIDs
	var note string
	src, err := x.read(target, x.room, func(identity includeIDs) bool {
		id = identity
		note = x.duplicate(ref, shown, key, id)
		return note != ""
	})
	if err != nil {
		if x.scoped != nil {
			return "", nil, err
		}
		return fmt.Sprintf("@%s (uah could not include %s: %s)", ref, target, reason(err)), nil, nil
	}
	if note != "" {
		return note, nil, x.verifyDuplicate(target, id, depth)
	}
	body := string(src.data)
	truncated := x.scoped != nil && len(src.data) > x.room
	if truncated {
		body = instructionPrefix(body, x.room)
	}
	body = strings.TrimSpace(body)
	if len(body) > x.room {
		body = cutAt(body, x.room)
		truncated = true
	}
	if truncated {
		body += fmt.Sprintf("\n(cut: the included files passed %d bytes; read %s for the rest)", MaxIncludeBytes, shown)
	}
	expansion := id.expansion(body)
	if expansion == id.file {
		key = resolved // no relative references depend on the link's directory
	}
	x.seen[key] = depth
	x.rememberFile(key, expansion)
	// A relative include through a startup link across directories
	// cannot claim either the link or its target for scoped refresh.
	if key != resolved {
		key = ""
	}
	x.room -= len(body)
	header := fmt.Sprintf("<include path=%q>\n", shown)
	mark := len(x.spans)
	x.spans = append(x.spans, includeSpan{name: shown, key: key, start: at, cost: len(body)})
	body, nested, err := x.expandAt(body, target, depth, at+len(header))
	if err == nil {
		err = x.verifyHidden(src.hidden, target, depth)
	}
	if err != nil {
		return "", nil, err
	}

	expanded := header + body + "\n</include>"
	x.spans[mark].end = at + len(expanded)

	return expanded, append([]string{target}, nested...), nil
}

// Selected rules own their sections. User sources belong exclusively
// to the startup prompt, regardless of the verification route.
func (x *includer) reserved(key string, id includeIDs) (own, frozen bool) {
	own = x.own[key] || x.own[x.files[id.file]]
	if x.initial != nil {
		sum := includeKey(key)
		own = own || x.initial.Owner == sum || id.file != "" && x.initial.OwnerID == includeKey(id.file)
		frozen = x.initial.Seen[sum] || id.file != "" && x.initial.Seen[includeKey(id.file)] ||
			id.local != "" && x.initial.Seen[includeKey(id.local)]
	}

	return own, frozen
}

func (x *includer) duplicate(ref, shown, key string, id includeIDs) string {
	own, frozen := x.reserved(key, id)
	if own {
		return fmt.Sprintf("@%s (%s is an instruction file of its own)", ref, shown)
	}
	if frozen || x.seen[key] != 0 || x.seen[x.files[id.file]] != 0 || x.seen[x.files[id.local]] != 0 {
		return fmt.Sprintf("@%s (%s is included above)", ref, shown)
	}

	return ""
}

func (x *includer) read(target string, limit int, skip func(includeIDs) bool) (scopedSource, error) {
	if x.scoped == nil {
		if skip(expansionIDs(startupIdentity(target), startupIdentity(filepath.Dir(target)))) {
			return scopedSource{}, nil
		}
		data, err := os.ReadFile(target)

		return scopedSource{data: data}, err
	}
	rel, err := filepath.Rel(x.scoped.root.Name(), target)
	if err != nil {
		return scopedSource{}, fs.ErrPermission
	}

	return x.scoped.read(rel, limit, false, skip)
}

// includeRef is the path of an @ line: a line that is "@" and a path with
// no spaces.
func includeRef(line string) (string, bool) {
	ref, ok := strings.CutPrefix(line, "@")
	if !ok || ref == "" || strings.ContainsAny(ref, " \t") {
		return "", false
	}

	return ref, true
}

type includeFence string

func (f *includeFence) skip(line string) bool {
	marker := includeFence(fenceOf(line))
	if marker == "" {
		return *f != ""
	}
	switch *f {
	case "":
		*f = marker
	case marker:
		*f = ""
	}

	return true
}

// fenceOf is the fence a line opens or closes (``` or ~~~), or "".
func fenceOf(line string) string {
	for _, f := range []string{"```", "~~~"} {
		if strings.HasPrefix(line, f) {
			return f
		}
	}

	return ""
}

// resolveInclude makes an include's path absolute: ~/ from the home
// directory, a relative one from dir.
func resolveInclude(dir, p string) string {
	if rest, ok := strings.CutPrefix(p, "~/"); ok {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, rest)
		}
	}
	if filepath.IsAbs(p) {
		return filepath.Clean(p)
	}

	return filepath.Join(dir, p)
}

// canonical names a file the same way through any symbolic link.
func canonical(path string) string {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved
	}

	return filepath.Clean(path)
}

// reason is why a file could not be read, without the path os puts in its
// errors.
func reason(err error) string {
	if pe := (*fs.PathError)(nil); errors.As(err, &pe) {
		return pe.Err.Error()
	}

	return err.Error()
}

// cutAt shortens text to at most limit bytes, at a line's end when one is
// in the second half.
func cutAt(text string, limit int) string {
	head := text[:limit]
	for !utf8.ValidString(head) {
		head = head[:len(head)-1]
	}

	return head[:lineCut(head, limit)]
}

// Display and verification use the same newline boundary. A cut
// through the middle of a rune can never split a newline.
func lineCut(head string, limit int) int {
	if i := strings.LastIndexByte(head, '\n'); i > limit/2 {
		return i
	}

	return len(head)
}
