package contextprep

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Workspace's limits: each git command's time, the status lines, and the
// listing's entries.
const (
	gitWait        = 2 * time.Second
	statusLines    = 20
	listingEntries = 40
)

// Workspace is the "workspace" block: git's branch and short status, and
// the files git tracks by top directory, so the first turns need not
// explore. It is empty outside a git repository.
type Workspace struct{}

// Name is the block's name.
func (Workspace) Name() string { return keyWorkspace }

// Prepare gathers the block with read-only git commands.
func (Workspace) Prepare(ctx context.Context, f Facts) string {
	checkout := f.Checkout
	if checkout == nil {
		current := CurrentCheckout(ctx, f.Workspace)
		checkout = &current
	}
	st := gitState(ctx, f.Workspace, checkout.Branch)
	if st == "" {
		return ""
	}
	parts := []string{st}
	if files := listing(ctx, f.Workspace, MaxAdapterBytes-len(st)-100); files != "" {
		parts = append(parts, files)
	}

	return strings.Join(parts, "\n\n")
}

// Checkout identifies a workspace and its Git checkout. An attached
// branch stays the same as commits are made, while a detached checkout
// identifies the revision. The Git directory distinguishes worktrees.
type Checkout struct {
	Workspace, Root, GitDir, Branch string
}

// CurrentCheckout reads the small part of Git state that can invalidate
// the prepared context without repeating the status or file listing.
func CurrentCheckout(ctx context.Context, workspace string) Checkout {
	c := Checkout{Workspace: workspace}
	if workspace == "" || outsideGit(workspace) {
		return c
	}
	// One command on an ordinary branch. On an unborn branch rev-parse
	// still prints both paths before failing to resolve HEAD.
	out, err := git(ctx, workspace, "rev-parse", "--show-toplevel", "--absolute-git-dir", "--symbolic-full-name", "HEAD")
	// Git reference names cannot contain newlines. Both paths can.
	out = strings.TrimSuffix(out, "\n")
	end := strings.LastIndexByte(out, '\n')
	if end < 0 {
		return c
	}
	root, dir := checkoutPaths(ctx, workspace, out[:end])
	if root == "" || dir == "" {
		return c
	}
	c.Root, c.GitDir = root, dir
	ref := out[end+1:]
	switch {
	case err != nil:
		branch, _ := git(ctx, workspace, "branch", "--show-current")
		c.Branch = strings.TrimSuffix(branch, "\n")
	case ref == "HEAD":
		rev, _ := git(ctx, workspace, "rev-parse", "--short", "HEAD")
		c.Branch = strings.TrimSpace("(detached) " + strings.TrimSpace(rev))
	default:
		c.Branch = strings.TrimPrefix(ref, "refs/heads/")
	}

	return c
}

// outsideGit reports that no repository can hold the workspace: neither it
// nor a folder above it has a .git entry or, as a Git directory itself, a
// HEAD, and no variable names one. That is every request's answer in a plain
// folder, without starting git. In any doubt it reports false, and git
// decides.
func outsideGit(workspace string) bool {
	if os.Getenv("GIT_DIR") != "" {
		return false
	}
	dir, err := filepath.EvalSymlinks(workspace)
	if err != nil || !filepath.IsAbs(dir) {
		return false
	}
	for {
		for _, name := range []string{".git", "HEAD"} {
			if _, err := os.Lstat(filepath.Join(dir, name)); !errors.Is(err, fs.ErrNotExist) {
				return false
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return true
		}
		dir = parent
	}
}

// Git prints both paths verbatim. If the separator is ambiguous, ask
// for the root alone. Its final newline includes the separator, so even
// a root ending in a newline has an exact prefix in the original output.
func checkoutPaths(ctx context.Context, workspace, paths string) (string, string) {
	root, dir, _ := strings.Cut(paths, "\n")
	if !strings.Contains(dir, "\n") {
		return root, dir
	}
	line, err := git(ctx, workspace, "rev-parse", "--show-toplevel")
	if err != nil || !strings.HasSuffix(line, "\n") {
		return "", ""
	}
	dir, ok := strings.CutPrefix(paths, line)
	if !ok {
		return "", ""
	}

	return strings.TrimSuffix(line, "\n"), dir
}

// Git names can contain arbitrary bytes. Keep them intact in the
// checkout fingerprint, and escape invalid UTF-8 only for model text.
func gitText(name string) string {
	if utf8.ValidString(name) {
		return name
	}

	return strconv.Quote(name)
}

// Correction describes the current checkout without repeating the opening
// status and listing.
func (c Checkout) Correction() string {
	text := fmt.Sprintf("Working directory: %q\n", c.Workspace)
	if c.Branch == "" {
		return text + "Git checkout unavailable. Disregard the earlier Git snapshot."
	}

	return text + fmt.Sprintf("Git worktree: %q\nGit branch: %s\nDisregard the earlier status and file listing.", c.Root, gitText(c.Branch))
}

// gitState is the branch and the short status, or "" outside a git
// repository.
func gitState(ctx context.Context, workspace, branch string) string {
	if branch == "" {
		return ""
	}
	status, err := git(ctx, workspace, "status", "--short")
	if err != nil {
		return ""
	}
	lines := strings.Split(strings.TrimRight(status, "\n"), "\n")
	switch {
	case strings.TrimSpace(status) == "":
		lines = []string{"(clean)"}
	case len(lines) > statusLines:
		lines = append(lines[:statusLines], fmt.Sprintf("(%d more)", len(lines)-statusLines))
	}

	for i := range lines {
		lines[i] = gitText(lines[i])
	}

	return "Git branch: " + gitText(branch) + "\ngit status --short:\n" + strings.Join(lines, "\n")
}

// listing summarizes the files git tracks: each top directory with its
// file count, and the files at the top, in at most limit bytes.
func listing(ctx context.Context, workspace string, limit int) string {
	out, err := git(ctx, workspace, "ls-files")
	if err != nil {
		return ""
	}
	files := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if files[0] == "" {
		return ""
	}
	counts := map[string]int{}
	var order []string
	for _, f := range files {
		top, _, nested := strings.Cut(f, "/")
		if nested {
			top += "/"
		}
		if counts[top] == 0 {
			order = append(order, top)
		}
		counts[top]++
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Files (git ls-files: %d in all):", len(files))
	for i, top := range order {
		line := "\n" + gitText(top)
		if strings.HasSuffix(top, "/") {
			line = fmt.Sprintf("%s (%d files)", line, counts[top])
		}
		if i == listingEntries || b.Len()+len(line) > limit {
			fmt.Fprintf(&b, "\n(%d more entries)", len(order)-i)

			break
		}
		b.WriteString(line)
	}

	return b.String()
}

// git runs a read-only git command in the workspace.
func git(ctx context.Context, workspace string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, gitWait)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", workspace, "--no-optional-locks"}, args...)...)
	out, err := cmd.Output()
	if err != nil {
		return string(out), fmt.Errorf("failed to run git %s: %w", args[0], err)
	}

	return string(out), nil
}
