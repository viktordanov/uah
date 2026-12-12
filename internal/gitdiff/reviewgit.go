package gitdiff

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// reviewGit bounds the data retained from Git before parsing the map.
// Returning a write error also closes the pipe on an oversized diff.
func reviewGit(ctx context.Context, root string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append(safeConfig, args...)...)
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0", "GIT_NO_LAZY_FETCH=1")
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
	args = append(args, "diff", "--no-color", "--no-ext-diff", "--no-textconv", "--no-relative",
		"--src-prefix=a/", "--dst-prefix=b/", "--full-index", "--submodule=short", "--ignore-submodules=dirty",
		"--unified=10", "--find-renames", base)
	if commit != "" {
		args = append(args, commit)
	}

	return reviewGit(ctx, root, append(args, "--")...)
}
