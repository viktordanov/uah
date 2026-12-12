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
// file's directory, and "~/" against the home directory. Each file is
// expanded once, so a loop ends; a file that cannot be read, nests too
// deep, or does not fit is noted in place of its text.
type includer struct {
	// scoped confines changing and nested project references and tracks their versions.
	scoped  *scopedReader
	initial *initialIncludes
	// own are the instruction files themselves, which are never included.
	own map[string]bool
	// seen are the files already expanded.
	seen map[string]bool
	// room is what is left of MaxIncludeBytes.
	room int
}

// Patch checks carry the scope in the job. Keep only the remaining
// budget and path hashes, never the user's files or their names.
type initialIncludes struct {
	Owner string
	Seen  map[string]bool
	Room  int
}

func includeKey(path string) string {
	digest := sha256.Sum256([]byte(path))

	return hex.EncodeToString(digest[:])
}

func (x *includer) initialIncludes(root, path string) *initialIncludes {
	root = canonical(root)
	// A project cannot query whether the user loaded an external path.
	localKey := func(name string) string {
		rel, err := filepath.Rel(root, name)
		if err != nil || !filepath.IsLocal(rel) || !allowedPath(rel) {
			return ""
		}

		return includeKey(name)
	}
	state := &initialIncludes{Owner: localKey(canonical(path)), Room: x.room, Seen: map[string]bool{}}
	for key := range x.seen {
		if sum := localKey(key); sum != "" {
			state.Seen[sum] = true
		}
	}
	if state.Owner == "" && len(state.Seen) == 0 && state.Room == MaxIncludeBytes {
		return nil
	}

	return state
}

func newIncluder(files []File) *includer {
	x := &includer{own: map[string]bool{}, seen: map[string]bool{}, room: MaxIncludeBytes}
	for _, f := range files {
		x.own[canonical(f.Path)] = true
	}

	return x
}

// expand returns text with its @ lines expanded, and the files it
// included, in order. path is the file text came from; depth is how deep
// text is nested, 0 for an instruction file.
func (x *includer) expand(text, path string, depth int) (string, []string) {
	lines := strings.Split(text, "\n")
	var included []string
	fence := ""
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if f := fenceOf(trimmed); f != "" {
			switch fence {
			case "":
				fence = f
			case f:
				fence = ""
			}

			continue
		}
		ref, ok := includeRef(trimmed)
		if !ok || fence != "" {
			continue
		}
		if x.scoped != nil && !scopedReference(ref) {
			lines[i] = "@" + ref + " (uah could not include a protected path or a path outside the instruction root)"

			continue
		}
		var files []string
		lines[i], files = x.include(ref, resolveInclude(filepath.Dir(path), ref), depth+1)
		included = append(included, files...)
	}

	return strings.Join(lines, "\n"), included
}

// Reject protected components before resolveInclude cleans the path.
// An ordinary ../guide.md is allowed if the result stays in the root.
func scopedReference(ref string) bool {
	if strings.HasPrefix(ref, "~/") {
		return false
	}
	for name := range strings.SplitSeq(filepath.ToSlash(ref), "/") {
		if protectedDirectory(name) {
			return false
		}
	}

	return true
}

// include is the text that replaces the @ line ref, which names target.
func (x *includer) include(ref, target string, depth int) (string, []string) {
	key := target
	if x.scoped == nil {
		key = canonical(target)
	}
	own, seen := x.own[key], x.seen[key]
	if x.initial != nil {
		sum := includeKey(key)
		own = own || x.initial.Owner == sum
		seen = seen || x.initial.Seen[sum]
	}
	switch {
	case own:
		return fmt.Sprintf("@%s (%s is an instruction file of its own)", ref, target), nil
	case seen:
		return fmt.Sprintf("@%s (%s is included above)", ref, target), nil
	case depth > MaxIncludeDepth:
		return fmt.Sprintf("@%s (not included: includes nest deeper than %d; read %s if you need it)", ref, MaxIncludeDepth, target), nil
	}
	if x.room <= 0 {
		return fmt.Sprintf("@%s (not included: the included files passed %d bytes; read %s when you need it)", ref, MaxIncludeBytes, target), nil
	}
	data, err := x.read(target)
	if err != nil {
		return fmt.Sprintf("@%s (uah could not include %s: %s)", ref, target, reason(err)), nil
	}
	body := string(data)
	truncated := x.scoped != nil && len(data) > x.room
	if truncated {
		body = instructionPrefix(body, x.room)
	}
	body = strings.TrimSpace(body)
	x.seen[key] = true
	if len(body) > x.room {
		body = cutAt(body, x.room)
		truncated = true
	}
	if truncated {
		body += fmt.Sprintf("\n(cut: the included files passed %d bytes; read %s for the rest)", MaxIncludeBytes, target)
	}
	x.room -= len(body)
	body, nested := x.expand(body, target, depth)

	return fmt.Sprintf("<include path=%q>\n%s\n</include>", target, body), append([]string{target}, nested...)
}

func (x *includer) read(target string) ([]byte, error) {
	if x.scoped == nil {
		return os.ReadFile(target)
	}
	rel, err := filepath.Rel(x.scoped.root.Name(), target)
	if err != nil {
		return nil, fs.ErrPermission
	}

	return x.scoped.read(rel, min(x.room, MaxIncludeBytes), false)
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
	if i := strings.LastIndexByte(head, '\n'); i > limit/2 {
		head = head[:i]
	}

	return head
}
