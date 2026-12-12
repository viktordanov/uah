package gitdiff

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"path/filepath"
)

// Git's short diff can identify a moved gitlink, but it cannot describe
// changes inside a checkout. Asking Git to recurse also runs status with
// each child's own filters. Inspect each checkout separately with its
// filters disabled, including nested checkouts. A fixed commit never
// depends on the state of a checkout.
func cleanSubmodules(ctx context.Context, root string, sum hash.Hash) bool {
	dirs := []string{root}
	for i := 0; i < len(dirs); i++ {
		dir := dirs[i]
		if i > 0 {
			initialized, err := hasCheckout(dir)
			if err != nil {
				return false
			}
			if !initialized {
				continue
			}
			if !cleanCheckout(ctx, dir, sum) {
				return false
			}
		}
		var index gitlinks
		cmd := reviewCommand(ctx, dir, "ls-files", "--stage", "-z")
		cmd.Stdout = &index
		if cmd.Run() != nil || len(index.tail) != 0 || len(dirs)+len(index.paths) > maxUntracked+1 {
			return false
		}
		for _, path := range index.paths {
			dirs = append(dirs, filepath.Join(dir, path))
		}
	}

	return true
}

// An uninitialized submodule has no checkout to inspect. Never descend
// through a symlink standing in for a tracked directory.
func hasCheckout(dir string) (bool, error) {
	resolved, err := filepath.EvalSymlinks(dir)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil || resolved != dir {
		return false, os.ErrInvalid
	}
	if entry, err := os.Lstat(dir); err != nil || !entry.IsDir() {
		return false, os.ErrInvalid
	}
	info, err := os.Lstat(filepath.Join(dir, ".git"))
	if errors.Is(err, os.ErrNotExist) {
		return false, emptyCheckout(dir)
	}
	if err != nil || (!info.IsDir() && !info.Mode().IsRegular()) {
		return false, os.ErrInvalid
	}

	return true, nil
}

// An ordinary nonempty directory in place of a gitlink is ambiguous.
func emptyCheckout(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := f.Readdirnames(1); errors.Is(err, io.EOF) {
		return nil
	}

	return os.ErrInvalid
}

func cleanCheckout(ctx context.Context, dir string, sum hash.Hash) bool {
	if root, err := Root(ctx, dir); err != nil || root != dir {
		return false
	}
	// An empty repository can report clean status without having any
	// revision. Include each initialized checkout in the digest even
	// if the parent index hides a move or the checkout disappears.
	head, err := reviewGit(ctx, dir, "rev-parse", "--verify", "--quiet", "HEAD^{commit}")
	if err != nil || head == "" {
		return false
	}
	fmt.Fprintf(sum, "\x00checkout\x00%s\x00%s\x00", dir, head)
	args, err := reviewFilters(ctx, dir)
	if err != nil {
		return false
	}
	args = append(args, "status", "--porcelain", "-z", "--untracked-files=normal", "--ignore-submodules=dirty")
	out, err := reviewGit(ctx, dir, args...)

	return err == nil && out == ""
}

// Stream the index. The size of an otherwise clean repository must not
// consume the review map's limit. Only gitlink names and an unfinished
// record survive a write. Neither .gitmodules nor a particular checkout
// layout is required for a gitlink to exist.
type gitlinks struct {
	paths []string
	tail  []byte
}

func (g *gitlinks) Write(p []byte) (int, error) {
	g.tail = append(g.tail, p...)
	data := g.tail
	for {
		line, rest, ok := bytes.Cut(data, []byte{0})
		if !ok {
			break
		}
		if bytes.HasPrefix(line, []byte("160000 ")) {
			_, path, found := bytes.Cut(line, []byte{'\t'})
			if !found || len(g.paths) >= maxUntracked || len(path) > maxReviewMap || !filepath.IsLocal(string(path)) {
				return 0, os.ErrInvalid
			}
			g.paths = append(g.paths, string(path))
		}
		data = rest
	}
	if len(data) > maxReviewMap {
		return 0, os.ErrInvalid
	}
	g.tail = g.tail[:copy(g.tail, data)]

	return len(p), nil
}
