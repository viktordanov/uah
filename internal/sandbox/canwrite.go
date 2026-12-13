package sandbox

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// CanWrite reports whether the policy lets a sandboxed command write path,
// as Codex's can_write_path does for apply_patch: anything in FullAccess,
// and otherwise a path under a writable root (only the TempDir in ReadOnly)
// that is not a protected path. Symlinks in the path's existing part are
// resolved first, so a link cannot lead out of a root.
func (p Policy) CanWrite(path string) bool {
	return p.CanWriteResolved(ResolvePath(path))
}

// CanWriteResolved is CanWrite for a path ResolvePath returned: it takes
// path as it is, without following its symlinks again, for a caller that
// then writes that exact path without following symlinks. The path is
// spelled with the roots, in one snapshot (layout), and one that does not
// spell is not writable.
func (p Policy) CanWriteResolved(path string) bool {
	if p.Mode == FullAccess {
		return true
	}
	l := p.layout()
	path, ok := l.sp.spell(path)

	return ok && l.canWrite(path)
}

// canWrite checks a path already spelled in this layout.
func (l layout) canWrite(path string) bool {
	inside := false
	for _, r := range l.roots {
		if within(path, r.root) {
			inside = true
		}
		for _, protected := range r.protected {
			if protects(protected, path) {
				return false
			}
		}
	}

	return inside
}

// Changeable reports whether a sandboxed command could change the file at
// path or put another in its place: the file or its directory is writable
// (with symlinks resolved), or a symlink on the way lies in a directory
// that is, so a command could point it elsewhere. A program that runs
// outside the sandbox must not be changeable.
func (p Policy) Changeable(path string) bool {
	path = filepath.Clean(path)
	if p.CanWrite(path) || p.CanWrite(filepath.Dir(path)) {
		return true
	}
	for dir := path; filepath.Dir(dir) != dir; dir = filepath.Dir(dir) {
		if info, err := os.Lstat(dir); err == nil && info.Mode()&os.ModeSymlink != 0 && p.CanWrite(filepath.Dir(dir)) {
			return true
		}
	}

	return false
}

// ChangeableProgram reports whether a sandboxed command could change the
// program that path runs, or which program it runs, for a program that
// runs outside the sandbox: path, each symlink its name leads through,
// and the program at the end, each by Changeable, so a link in the middle
// of a chain that a command could point elsewhere counts as surely as the
// file does. A path, or its directory, whose spelling is unknown
// (Canonical) counts as changeable, since Changeable cannot tell it is
// not. at is the first path that is.
func (p Policy) ChangeableProgram(path string) (at string, changeable bool) {
	path = filepath.Clean(path)
	for range maxLinks + 1 {
		if p.Changeable(path) {
			return path, true
		}
		for _, q := range []string{path, filepath.Dir(path)} {
			if _, ok := Canonical(q); !ok {
				return path, true
			}
		}
		info, err := os.Lstat(path)
		if err != nil || info.Mode()&os.ModeSymlink == 0 {
			// The name is no link: what is left are links among its
			// directories, which ResolvePath follows.
			resolved := ResolvePath(path)
			if resolved == path {
				return "", false
			}
			path = resolved

			continue
		}
		target, err := os.Readlink(path)
		if err != nil {
			return path, true
		}
		if !filepath.IsAbs(target) {
			target = filepath.Join(filepath.Dir(path), target)
		}
		path = filepath.Clean(target)
	}

	return path, true // a chain too long to follow
}

// Protects reports whether path is, or is inside, a path the policy keeps
// read-only: a protected path of one of its writable roots, or one of its
// ReadOnly paths, also under another name. A writable root there would
// open part of it again, as Seatbelt's rule for the inner root and
// bubblewrap's later bind would, so the engine grants no such directory.
// A path that does not spell counts as protected.
func (p Policy) Protects(path string) bool {
	l := p.layout()
	path, ok := l.sp.canonical(path)
	if !ok || l.insideReadOnly(path) {
		return true
	}
	for _, r := range l.roots {
		for _, protected := range r.protected {
			if protects(protected, path) {
				return true
			}
		}
	}

	return false
}

// Holds reports whether dir is, or holds, one of the policy's writable
// roots, by name without case or by identity. A grant there would take in
// that root's protected paths under a name the sandbox may not compare
// them by, so the engine grants no such directory. A directory that does
// not spell counts as holding one.
func (p Policy) Holds(dir string) bool {
	l := p.layout()
	dir, ok := l.sp.canonical(dir)

	return !ok || slices.ContainsFunc(l.roots, func(r rootLayout) bool { return holds(dir, r.root) })
}

// InRoot reports whether path is one of the policy's writable roots or
// inside one, by name without case or by identity. A grant there adds
// nothing it may write, and under another spelling than the root's it
// could keep its protected paths out of the root's rule in Seatbelt, which
// compares names as strings, so the engine leaves it out. A path that does
// not spell counts as inside one.
func (p Policy) InRoot(path string) bool {
	l := p.layout()
	path, ok := l.sp.canonical(path)

	return !ok || slices.ContainsFunc(l.roots, func(r rootLayout) bool { return holds(r.root, path) })
}

// protects reports whether the protected path covers path: path is it or
// inside it, its names compared without case, as macOS's default file
// system and Linux's casefold directories compare them; or path, or one of
// its existing directories, is the protected file itself under another
// name. A case alias such as .GIT or SANDBOX then cannot lead a write
// into a protected directory.
func protects(protected, path string) bool {
	if withinFold(path, protected) {
		return true
	}
	target, err := os.Stat(protected)
	if err != nil {
		return false
	}
	for dir := path; ; dir = filepath.Dir(dir) {
		if info, err := os.Stat(dir); err == nil && os.SameFile(info, target) {
			return true
		}
		if filepath.Dir(dir) == dir {
			return false
		}
	}
}

// withinFold is within with each name compared without case.
func withinFold(path, root string) bool {
	names := strings.Split(filepath.Clean(path), string(filepath.Separator))
	rootNames := strings.Split(filepath.Clean(root), string(filepath.Separator))
	if len(names) < len(rootNames) {
		return false
	}
	for i, name := range rootNames {
		if !strings.EqualFold(name, names[i]) {
			return false
		}
	}

	return true
}

// ResolvePath makes path absolute and resolves the symlinks of its deepest
// existing ancestor; a dangling link is followed to its target.
func ResolvePath(path string) string {
	return resolveDepth(path, 0)
}

func resolveDepth(path string, depth int) string {
	path, err := filepath.Abs(path)
	if err != nil {
		return filepath.Clean(path)
	}
	rest := ""
	for dir := path; ; {
		if resolved, err := filepath.EvalSymlinks(dir); err == nil {
			return filepath.Join(resolved, rest)
		}
		if target, err := os.Readlink(dir); err == nil && depth < maxLinks {
			if !filepath.IsAbs(target) {
				target = filepath.Join(filepath.Dir(dir), target)
			}

			return resolveDepth(filepath.Join(target, rest), depth+1)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return path
		}
		rest = filepath.Join(filepath.Base(dir), rest)
		dir = parent
	}
}

// maxLinks bounds how many dangling links ResolvePath follows.
const maxLinks = 40

// within reports whether path is root or under it.
func within(path, root string) bool {
	rel, err := filepath.Rel(root, path)

	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
