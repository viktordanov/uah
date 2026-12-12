package gitdiff

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
)

// reviewGit bounds the data retained from Git before parsing the map.
// Returning a write error also closes the pipe on an oversized diff.
func reviewGit(ctx context.Context, root string, args ...string) (string, error) {
	cmd := reviewCommand(ctx, root, args...)
	var out reviewBuffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("failed to read the review diff: %w", err)
	}

	return out.buf.String(), nil
}

func reviewCommand(ctx context.Context, root string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "git", append(safeConfig, args...)...)
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0", "GIT_NO_LAZY_FETCH=1", "GIT_DIFF_OPTS=")

	return cmd
}

type reviewBuffer struct{ buf bytes.Buffer }

func (b *reviewBuffer) Write(p []byte) (int, error) {
	if len(p) > maxReviewData-b.buf.Len() {
		return 0, errors.New("git output exceeded the review map limit")
	}
	return b.buf.Write(p)
}

// A missing object, a broken ref and an unborn branch can all fail
// rev-parse. Only an absent local branch permits an empty-tree diff.
// Inspect the immediate target so a dangling symbolic branch fails closed.
func reviewUnborn(ctx context.Context, root string) bool {
	ref, err := reviewGit(ctx, root, "symbolic-ref", "--quiet", "--no-recurse", "HEAD")
	ref = strings.TrimSuffix(ref, "\n")
	if err != nil || !strings.HasPrefix(ref, "refs/heads/") {
		return false
	}
	if _, err := reviewGit(ctx, root, "check-ref-format", ref); err != nil {
		return false
	}
	// --exists checks the ref independently of its object. Only status
	// 2 means absent. Lookup errors and unsupported Git versions do not.
	_, err = reviewGit(ctx, root, "show-ref", "--exists", ref)
	exit, ok := errors.AsType[*exec.ExitError](err)

	return ok && exit.ExitCode() == 2
}

// A shallow boundary hides parents from rev-list. Only a commit object
// without a parent header represents a root commit. For merges use the
// first parent, even if a different parent also happens to be available.
func reviewCommitBase(ctx context.Context, root, commit string) (string, error) {
	data, err := reviewGit(ctx, root, "cat-file", "commit", commit)
	if err != nil {
		return "", err
	}
	headers, _, _ := strings.Cut(data, "\n\n")
	for line := range strings.SplitSeq(headers, "\n") {
		parent, ok := strings.CutPrefix(line, "parent ")
		if !ok {
			continue
		}
		id, err := reviewGit(ctx, root, "rev-parse", "--verify", "--quiet", "--end-of-options", parent+"^{commit}")
		if err != nil || strings.TrimSpace(id) != parent {
			return "", nil // report an unverified scope, never substitute the empty tree
		}

		return parent, nil
	}

	return emptyTree(ctx, root)
}

func reviewFilters(ctx context.Context, root string) ([]string, error) {
	// A work-tree diff can invoke a clean or process filter even with
	// --no-ext-diff and --no-textconv. Disable every configured driver.
	keys, err := reviewGit(ctx, root, "config", "--name-only", "--null", "--list")
	if err != nil {
		return nil, err
	}
	var args []string
	for key := range strings.SplitSeq(keys, "\x00") {
		if !strings.HasPrefix(key, "filter.") {
			continue
		}
		switch {
		case strings.HasSuffix(key, ".clean"), strings.HasSuffix(key, ".process"):
			args = append(args, "-c", key+"=")
		case strings.HasSuffix(key, ".required"):
			args = append(args, "-c", key+"=false")
		}
	}

	return args, nil
}

func reviewDiffArgs(ctx context.Context, root string) ([]string, error) {
	args, err := reviewFilters(ctx, root)
	if err != nil {
		return nil, err
	}
	// Keep presentation settings out of both the line map and its digest.
	// Allow inexact renames for as many files as the map can hold.
	args = append(args, "diff", "--no-color", "--no-ext-diff", "--no-textconv", "--no-relative",
		"--src-prefix=a/", "--dst-prefix=b/", "--full-index", "--submodule=short", "--ignore-submodules=dirty",
		"--unified=10", "--inter-hunk-context=0", "--diff-algorithm=myers", "--indent-heuristic",
		"--find-renames", "-l"+strconv.Itoa(maxUntracked), "-O"+os.DevNull)

	return args, nil
}
