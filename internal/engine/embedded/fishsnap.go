package embedded

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/sandbox"
	"github.com/viktordanov/uah/internal/shellenv"
)

// fishSnapshotTimeout bounds the three fish runs a snapshot takes; a
// configuration that takes longer, or waits for input, keeps the
// session reading it for each command.
var fishSnapshotTimeout = 5 * time.Second

// fishSnapshotDir is where a session's fish snapshot lies, beside its
// temporary directory, not in it: the sandbox keeps it read-only.
const fishSnapshotDir = "shell"

// fishSnapshots are the sessions' fish snapshots (shellenv.FishSnapshot),
// taken once per session while the engine keeps it, so a resume takes a
// new one.
type fishSnapshots struct{ m sync.Map } // session ID -> *fishSnapshot

type fishSnapshot struct {
	once sync.Once
	path string // "" while the session's fish reads its configuration
	dir  string
}

func (f *fishSnapshots) get(id string) *fishSnapshot {
	s, _ := f.m.LoadOrStore(id, &fishSnapshot{})

	return s.(*fishSnapshot) //nolint:forcetypeassert // only fishSnapshots stores
}

// forget removes a session's snapshot, which holds what its configuration
// exported, when the session closes.
func (f *fishSnapshots) forget(id string) {
	if s, ok := f.m.LoadAndDelete(id); ok {
		if dir := s.(*fishSnapshot).dir; dir != "" { //nolint:forcetypeassert // as get
			_ = os.RemoveAll(dir)
		}
	}
}

func (f *fishSnapshots) close() {
	f.m.Range(func(id, _ any) bool { f.forget(id.(string)); return true }) //nolint:forcetypeassert // as get
}

// shellArgv is the shell the session's commands run in, with its
// arguments: fish reads the session's snapshot instead of its
// configuration when one could be taken, and any other shell starts as
// it does. It sets w.fishDir, which the policies keep read-only.
func (w *wiring) shellArgv(req core.Request, opsDir, realShell string) []string {
	if !shellenv.IsFish(realShell) || w.e.cfg.SandboxDir == "" {
		return []string{realShell}
	}
	snap := w.e.fish.get(req.SessionID)
	snap.once.Do(func() {
		snap.dir = filepath.Join(opsDir, fishSnapshotDir)
		var err error
		if snap.path, err = w.takeFishSnapshot(req, snap.dir, realShell); err != nil {
			snap.path = ""
			_ = os.RemoveAll(snap.dir)
			if !errors.Is(err, sandbox.ErrUnavailable) {
				_, _ = fmt.Fprintf(w.l.Stderr, "embedded: fish reads its configuration for each command: %v\n", err)
			}
		}
	})
	if snap.path == "" {
		return []string{realShell}
	}
	w.fishDir = snap.dir

	return append([]string{realShell}, shellenv.FishArgs(snap.path)...)
}

// takeFishSnapshot runs fish as the session's commands run, in the
// read-only sandbox without network, in the workspace, with no input, so
// its configuration runs sandboxed as each command's does, and nothing
// it starts outlives the dump or the timeout. uah writes the snapshot, outside the
// sandbox.
func (w *wiring) takeFishSnapshot(req core.Request, dir, realShell string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), fishSnapshotTimeout)
	defer cancel()
	p := w.policy(req, sandbox.ReadOnly)
	run := func(ctx context.Context, args []string, command string) (string, error) {
		script, err := sandbox.ShellCommand(w.e.cfg.SandboxDir, p, w.e.cfg.Env, append([]string{realShell}, args...)) //nolint:contextcheck,nolintlint // on Linux, the sandbox probes bwrap once per process, with its own timeout; not on darwin
		if err != nil {
			return "", err
		}
		cmd := exec.CommandContext(ctx, script, "-c", command)
		cmd.Dir = req.Workspace
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
		cmd.WaitDelay = time.Second
		out, err := cmd.Output()
		if cmd.Process != nil {
			// What the configuration started in the background is in the
			// group, which lasts while any of it runs.
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
		if ctx.Err() != nil {
			return "", fmt.Errorf("fish took longer than %v", fishSnapshotTimeout)
		}

		return string(out), err
	}
	write := func(content string) (string, error) { return sandbox.WriteTrusted(dir, "fish-", content) }

	return shellenv.FishSnapshot(ctx, run, write)
}
