package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
)

// Git reads only fixed filenames in a private temporary directory. Both
// merge-file and diff write their previews to stdout. Never run commands,
// external diff drivers or converters supplied by the inputs.
func git(ctx context.Context, dir string, maxExit int, args ...string) ([]byte, int, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "LC_ALL=C",
		"GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0",
		"GIT_CEILING_DIRECTORIES=" + filepath.Dir(dir),
	}
	out, err := cmd.Output()
	if err == nil {
		return out, 0, nil
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() > 0 && exit.ExitCode() <= maxExit && len(out) > 0 {
		return out, exit.ExitCode(), nil
	}

	return nil, 0, fmt.Errorf("git %s: %w", args[0], err)
}

func diff(ctx context.Context, dir, left, right string) (string, error) {
	out, _, err := git(ctx, dir, 1, "diff", "--no-index", "--no-color", "--no-ext-diff", "--no-textconv", "--unified=2", "--", left, right)

	return string(out), err
}

func upstreamDiff(ctx context.Context, base, candidate []byte) (string, error) {
	p, err := mergeText(ctx, base, candidate, nil, true)

	return p.upstream, err
}

type preview struct {
	merged         []byte
	conflicts      int
	upstream, diff string
}

func mergeText(ctx context.Context, base, candidate, local []byte, details bool) (preview, error) {
	var p preview
	dir, err := os.MkdirTemp("", "uah-upstreamreview-")
	if err != nil {
		return p, fmt.Errorf("create preview directory: %w", err)
	}
	defer os.RemoveAll(dir)
	for name, data := range map[string][]byte{"base": base, "candidate": candidate, "local": local} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			return p, fmt.Errorf("write temporary %s: %w", name, err)
		}
	}
	if details {
		p.upstream, err = diff(ctx, dir, "base", "candidate")
		if err != nil {
			return p, err
		}
	}
	if local == nil {
		return p, nil
	}
	// Git reports the number of conflicting regions, capped at 127.
	p.merged, p.conflicts, err = git(ctx, dir, 127, "merge-file", "--stdout", "--diff3", "local", "base", "candidate")
	if err != nil || !details {
		return p, err
	}
	if err := os.WriteFile(filepath.Join(dir, "preview"), p.merged, 0o600); err != nil {
		return p, fmt.Errorf("write temporary preview: %w", err)
	}
	p.diff, err = diff(ctx, dir, "local", "preview")

	return p, err
}
