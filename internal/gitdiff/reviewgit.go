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
	cmd := exec.CommandContext(ctx, "git", append(safeConfig, args...)...)
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0", "GIT_NO_LAZY_FETCH=1", "GIT_DIFF_OPTS=")
	var out reviewBuffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("failed to read the review diff: %w", err)
	}

	return out.buf.String(), nil
}

type reviewBuffer struct{ buf bytes.Buffer }

func (b *reviewBuffer) Write(p []byte) (int, error) {
	if len(p) > maxReviewData-b.buf.Len() {
		return 0, errors.New("git output exceeded the review map limit")
	}
	return b.buf.Write(p)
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

func reviewDiff(ctx context.Context, root, base, commit string) (string, error) {
	// A work-tree diff can invoke a clean or process filter even with
	// --no-ext-diff and --no-textconv. Disable every configured driver.
	keys, err := reviewGit(ctx, root, "config", "--name-only", "--null", "--list")
	if err != nil {
		return "", err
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
	// Keep presentation settings out of both the line map and its digest.
	// Allow inexact renames for as many files as the map can hold.
	args = append(args, "diff", "--no-color", "--no-ext-diff", "--no-textconv", "--no-relative",
		"--src-prefix=a/", "--dst-prefix=b/", "--full-index", "--submodule=short", "--ignore-submodules=dirty",
		"--unified=10", "--inter-hunk-context=0", "--diff-algorithm=myers", "--indent-heuristic",
		"--find-renames", "-l"+strconv.Itoa(maxUntracked), "-O"+os.DevNull, base)
	if commit != "" {
		args = append(args, commit)
	}

	return reviewGit(ctx, root, append(args, "--")...)
}
