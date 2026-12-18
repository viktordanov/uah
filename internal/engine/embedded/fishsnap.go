package embedded

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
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

// fishSnapshotMaxOutput bounds what one fish run of a snapshot may print;
// a configuration that prints more keeps the session reading it.
const fishSnapshotMaxOutput = 16 << 20

// fishOutput keeps what fish prints, up to max bytes; past them, it calls
// over, which stops fish.
type fishOutput struct {
	b        strings.Builder
	max      int
	over     func()
	exceeded bool
}

func (o *fishOutput) Write(p []byte) (int, error) {
	if o.b.Len()+len(p) > o.max {
		if !o.exceeded {
			o.exceeded = true
			o.over()
		}

		return 0, errors.New("too much output")
	}

	return o.b.Write(p)
}

// fishSnapshotDir is where a session's fish snapshot lies, beside its
// temporary directory, not in it: the sandbox keeps it read-only.
const fishSnapshotDir = "shell"

// fishSnapshotName is the verified snapshot's name in fishSnapshotDir:
// the session's shell reads it once it is there.
const fishSnapshotName = "snapshot.fish"

// fishSnapshots are the sessions' fish snapshots (shellenv.FishSnapshot),
// taken once per session while the engine keeps it, so a resume takes a
// new one.
type fishSnapshots struct{ m sync.Map } // session ID -> *fishSnapshot

// fishSnapshot is one session's: taken in the background from its first
// run, while the model answers, and read by each command that starts
// after it is ready.
type fishSnapshot struct {
	mu      sync.Mutex
	dir     string
	cancel  context.CancelFunc
	done    chan struct{}
	stopped bool
}

func (f *fishSnapshots) get(id string) *fishSnapshot {
	s, _ := f.m.LoadOrStore(id, &fishSnapshot{})

	return s.(*fishSnapshot) //nolint:forcetypeassert // only fishSnapshots stores
}

// forget stops a session's snapshot and removes it, since it holds what
// the configuration exported, when the session closes.
func (f *fishSnapshots) forget(id string) {
	if s, ok := f.m.LoadAndDelete(id); ok {
		s.(*fishSnapshot).stop() //nolint:forcetypeassert // as get
	}
}

func (f *fishSnapshots) close() {
	f.m.Range(func(id, _ any) bool { f.forget(id.(string)); return true }) //nolint:forcetypeassert // as get
}

// start takes the snapshot in the background, once, unless stopped. It
// first empties dir, which a session that ended without stop, in a crash,
// can have left a snapshot in that nothing would check again, and makes
// it, since the sandbox protects only a directory that exists.
func (s *fishSnapshot) start(dir string, take func(ctx context.Context) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.done != nil || s.stopped {
		return nil
	}
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	s.dir, s.done = dir, make(chan struct{})
	ctx, cancel := context.WithTimeout(context.Background(), fishSnapshotTimeout)
	s.cancel = cancel
	go func() {
		defer close(s.done)
		defer cancel()
		_ = take(ctx)
	}()

	return nil
}

// stop cancels the snapshot, waits for it, and removes it.
func (s *fishSnapshot) stop() {
	s.mu.Lock()
	s.stopped = true
	done, dir := s.done, s.dir
	if s.cancel != nil {
		s.cancel()
	}
	s.mu.Unlock()
	if done != nil {
		<-done
	}
	if dir != "" {
		_ = os.RemoveAll(dir)
	}
}

// shellArgv is the shell the session's commands run in, with its
// arguments. For fish with a sandbox, it is /bin/sh, which starts fish
// with --no-config and the session's snapshot once the snapshot is
// there, and fish as it starts otherwise; the first call starts taking
// the snapshot. Any other shell starts as it does. It sets w.fishDir,
// which the policies keep read-only, also for the shell that takes the
// snapshot.
func (w *wiring) shellArgv(req core.Request, opsDir, realShell string) []string {
	if !shellenv.IsFish(realShell) || w.e.cfg.SandboxDir == "" {
		return []string{realShell}
	}
	dir := filepath.Join(opsDir, fishSnapshotDir)
	w.fishDir = dir
	stderr, p := w.l.Stderr, w.policy(req, sandbox.ReadOnly)
	err := w.e.fish.get(req.SessionID).start(dir, func(ctx context.Context) error {
		err := w.e.takeFishSnapshot(ctx, req.Workspace, p, dir, realShell)
		if err != nil && !errors.Is(err, sandbox.ErrUnavailable) && !errors.Is(err, context.Canceled) {
			_, _ = fmt.Fprintf(stderr, "embedded: fish reads its configuration for each command: %v\n", err)
		}

		return err
	})
	if err != nil {
		w.fishDir = ""
		_, _ = fmt.Fprintf(w.l.Stderr, "embedded: fish reads its configuration for each command: %v\n", err)

		return []string{realShell}
	}
	path := filepath.Join(dir, fishSnapshotName)
	snap := strings.Join(shellQuoteAll(append([]string{realShell}, shellenv.FishArgs(path)...)), " ")
	loader := "if [ -f " + shellQuote(path) + " ]; then exec " + snap + " \"$@\"; fi\nexec " + shellQuote(realShell) + " \"$@\"\n"

	return []string{"/bin/sh", "-c", loader, realShell}
}

func shellQuoteAll(words []string) []string {
	out := make([]string, len(words))
	for i, w := range words {
		out[i] = shellQuote(w)
	}

	return out
}

// takeFishSnapshot runs fish as the session's commands run, under p (the
// read-only sandbox without network), in the workspace, with no input,
// so its configuration runs sandboxed as each command's does, and nothing
// it starts outlives the dump or ctx. uah writes the snapshot, outside
// the sandbox, and moves it to fishSnapshotName once it checked it, so no
// command reads one it has not checked; on failure it removes what it
// wrote.
func (e *Engine) takeFishSnapshot(ctx context.Context, workspace string, p sandbox.Policy, dir, realShell string) error {
	run := func(ctx context.Context, args []string, command string) (string, error) {
		script, err := sandbox.ShellCommand(e.cfg.SandboxDir, p, e.cfg.Env, append([]string{realShell}, args...)) //nolint:contextcheck,nolintlint // on Linux, the sandbox probes bwrap once per process, with its own timeout; not on darwin
		if err != nil {
			return "", err
		}
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		out := &fishOutput{max: fishSnapshotMaxOutput, over: cancel}
		cmd := exec.CommandContext(ctx, script, "-c", command)
		cmd.Dir, cmd.Stdout = workspace, out
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
		cmd.WaitDelay = time.Second
		err = cmd.Run()
		if cmd.Process != nil {
			// What the configuration started in the background is in the
			// group, which lasts while any of it runs.
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
		switch {
		case out.exceeded:
			return "", fmt.Errorf("fish printed more than %d bytes", fishSnapshotMaxOutput)
		case errors.Is(ctx.Err(), context.DeadlineExceeded):
			return "", fmt.Errorf("fish took longer than %v", fishSnapshotTimeout)
		case ctx.Err() != nil:
			return "", ctx.Err()
		}

		return out.b.String(), err
	}
	var written string
	write := func(content string) (string, error) {
		path, err := sandbox.WriteTrusted(dir, "fish-", content)
		written = path

		return path, err
	}
	path, err := shellenv.FishSnapshot(ctx, run, write)
	if err == nil {
		err = os.Rename(path, filepath.Join(dir, fishSnapshotName))
	}
	if err != nil && written != "" {
		_ = os.Remove(written)
	}

	return err
}
