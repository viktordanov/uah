package embedded

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/viktordanov/uah-core/harness/tool"

	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/review"
	"github.com/viktordanov/uah/internal/sandbox"
	uahsession "github.com/viktordanov/uah/internal/session"
)

// reviewShell is the shell the reviewer's commands run in: POSIX, whatever
// the user's login shell is, since the model writes POSIX commands.
const reviewShell = "/bin/sh"

// maxReviewOutput is how much of a reviewer's command output is read; the
// reviewer cuts it to its own budget.
const maxReviewOutput = 1 << 20

// reviewCommands runs the auto-reviewer's commands as Codex runs its
// reviewer's: in the read-only sandbox, without network, with the
// environment policy, and with a temporary directory of the reviewer's own
// (operations/<session>/review-tmp), the only place it can write. Without a
// configured or available sandbox, or under a tool policy that does not
// allow Bash, the reviewer gets no commands.
func (w *wiring) reviewCommands(req core.Request) reviewTools {
	if w.e.cfg.Sandbox == nil || req.Workspace == "" || !w.e.cfg.Tools.Allows(tool.BashName) {
		return reviewTools{}
	}
	p := sandbox.Policy{
		Mode: sandbox.ReadOnly, Workspace: req.Workspace,
		TempDir: uahsession.ReviewTempDir(w.l.SessionsDir, req.SessionID),
	}
	p.SetEnv = map[string]string{uahsession.GoCacheEnv: w.cacheLease.Path(w.l.SessionsDir, req.SessionID, p.TempDir)}
	shell, err := sandbox.Shell(w.e.cfg.SandboxDir, p, w.e.cfg.Env, reviewShell)
	if err != nil {
		if !errors.Is(err, sandbox.ErrUnavailable) {
			_, _ = fmt.Fprintf(w.l.Stderr, "embedded: the auto-reviewer runs no commands: %v\n", err)
		}

		return reviewTools{}
	}
	workspace := req.Workspace
	run := func(ctx context.Context, command, workdir string) (string, int, error) {
		if err := w.cacheLease.PrepareGoCache(w.l.SessionsDir, req.SessionID, uahsession.ReviewTempDirName, command); err != nil {
			return "", -1, err
		}

		return runReviewCommand(ctx, shell, command, resolveDir(workspace, workdir))
	}

	return reviewTools{run: run, read: reviewReader(shell, workspace)}
}

// reviewTools are the reviewer's command runner and file reader; both
// are nil without a sandbox.
type reviewTools struct {
	run  review.Runner
	read review.Reader
}

// reviewReader reads a whole file for the reviewer's read_file through
// the same read-only sandbox as its commands, so it sees what they may
// see. The path resolves outside the sandbox; the content comes from it.
func reviewReader(shell, workspace string) review.Reader {
	return func(ctx context.Context, path string) (string, string, []byte, error) {
		asked, resolved, err := resolvePinned(workspace, path)
		if err != nil {
			return "", "", nil, err
		}
		if info, err := os.Stat(resolved); err != nil || !info.Mode().IsRegular() {
			return "", "", nil, errors.New("not a regular file")
		}
		// Read one byte past the cap at most: that byte already shows the
		// file cannot be pinned.
		cmd := exec.CommandContext(ctx, shell, "-c", fmt.Sprintf("exec head -c %d -- %s", maxReviewOutput+1, shellQuote(resolved)))
		cmd.Dir = workspace
		out := &capped{max: maxReviewOutput}
		errOut := &capped{max: 4096}
		cmd.Stdout, cmd.Stderr = out, errOut
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
		cmd.WaitDelay = time.Second
		if err := cmd.Run(); err != nil {
			return "", "", nil, fmt.Errorf("%w: %s", err, strings.TrimSpace(errOut.String()))
		}
		if out.cut {
			return "", "", nil, review.ErrFileTooLarge
		}

		return asked, resolved, out.buf.Bytes(), nil
	}
}

// resolvePinned is path made absolute against the workspace, and the file
// it resolves to through symlinks. The path is not cleaned: the shell
// follows link/.. through the link's target, and so does EvalSymlinks.
func resolvePinned(workspace, path string) (asked, resolved string, err error) {
	asked = path
	if !filepath.IsAbs(path) {
		asked = workspace + string(filepath.Separator) + path
	}
	resolved, err = filepath.EvalSymlinks(asked)

	return asked, resolved, err
}

// shellQuote quotes s as one POSIX shell word.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// resolveDir is workdir, relative to the workspace, or the workspace.
func resolveDir(workspace, workdir string) string {
	switch {
	case workdir == "":
		return workspace
	case filepath.IsAbs(workdir):
		return workdir
	default:
		return filepath.Join(workspace, workdir)
	}
}

// runReviewCommand runs command with the sandboxing shell until it exits
// or ctx ends, reading at most maxReviewOutput bytes of its output.
func runReviewCommand(ctx context.Context, shell, command, dir string) (string, int, error) {
	cmd := exec.CommandContext(ctx, shell, "-c", command)
	cmd.Dir = dir
	out := &capped{max: maxReviewOutput}
	cmd.Stdout, cmd.Stderr = out, out
	// A foreground build can outlive a canceled /bin/sh and keep using
	// the review cache. Signal only this command's group from Cancel,
	// never by a saved group ID after Run returns.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = time.Second
	err := cmd.Run()
	if ctx.Err() != nil {
		return reviewOutput(out), -1, fmt.Errorf("stopped: %w", ctx.Err())
	}
	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		return reviewOutput(out), exit.ExitCode(), nil
	}
	if err != nil {
		return reviewOutput(out), -1, err
	}

	return reviewOutput(out), 0, nil
}

// capped keeps the first max bytes written to it and drops the rest;
// cut says some were dropped. The buffer is not embedded: io.Copy, as
// os/exec copies a command's output, would call its ReadFrom and skip the
// cap.
type capped struct {
	buf bytes.Buffer
	max int
	cut bool
}

func (c *capped) Write(p []byte) (int, error) {
	room := c.max - c.buf.Len()
	if room > 0 {
		c.buf.Write(p[:min(len(p), room)])
	}
	if len(p) > room {
		c.cut = true
	}

	return len(p), nil
}

func (c *capped) String() string { return c.buf.String() }

// droppedReviewOutput ends output past the cap, so the reviewer cannot
// take the last bytes it kept for the end of the output.
const droppedReviewOutput = "\n[uah dropped the output after its first 1 MiB; read the rest in smaller parts]"

// reviewOutput is what the reviewer reads of out.
func reviewOutput(out *capped) string {
	if out.cut {
		return out.String() + droppedReviewOutput
	}

	return out.String()
}
