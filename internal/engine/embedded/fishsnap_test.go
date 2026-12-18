package embedded_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/engine/embedded"
	"github.com/viktordanov/uah/internal/sandbox"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/testing/fakellm"
)

// fishEnv is a workspace-write session whose shell is fish, configured
// from cfg (XDG_CONFIG_HOME), as the commands' environment policy sets it.
type fishEnv struct {
	*env
	fish, cfg, tools string
	eng              *embedded.Engine
	s                *session.Session
	ev               *events
}

func (e *fishEnv) getenv(key string) string {
	if key == "SHELL" {
		return e.fish
	}

	return e.env.getenv(key)
}

// newFishEnv writes a fish configuration that puts a tool on PATH, sets a
// variable, defines a function in place and one to autoload, counts its
// runs in $TMPDIR, and reads only when interactive, then opens a session.
func newFishEnv(t *testing.T, config string, replies ...fakellm.Reply) *fishEnv {
	t.Helper()
	fish, err := exec.LookPath("fish")
	if err != nil {
		t.Skip("no fish here")
	}
	ws := t.TempDir()
	policy := sandbox.Policy{Mode: sandbox.WorkspaceWrite, Workspace: ws}
	if _, err := policy.Wrap([]string{"/bin/sh"}); err != nil {
		t.Skipf("no sandbox here: %v", err)
	}
	e := &fishEnv{env: newEnv(t, replies...), fish: fish, cfg: t.TempDir(), tools: t.TempDir()}
	e.Workspace = ws
	tool := filepath.Join(e.tools, "snaptool")
	require.NoError(t, os.WriteFile(tool, []byte("#!/bin/sh\necho tool\n"), 0o700))
	require.NoError(t, os.MkdirAll(filepath.Join(e.cfg, "fish", "functions"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(e.cfg, "fish", "functions", "autoloaded.fish"), []byte("function autoloaded; echo autoloaded; end\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(e.cfg, "fish", "config.fish"), []byte(strings.ReplaceAll(config, "TOOLS", e.tools)), 0o600))
	e.eng = embedded.New(embedded.Config{
		StateDir: e.StateDir, Provider: "openai", Getenv: e.getenv,
		Sandbox: &policy, SandboxDir: filepath.Join(e.StateDir, "sandbox"),
		Env:      sandbox.EnvPolicy{Set: map[string]string{"XDG_CONFIG_HOME": e.cfg, "XDG_DATA_HOME": filepath.Join(e.cfg, "data")}},
		Approver: approval.New(approval.Config{}),
	})
	t.Cleanup(func() { _ = e.eng.Close() }) // after the session's, before the directories go
	e.s, err = session.Open(context.Background(), e.eng, session.Options{
		Settings: e.settings(), Interactive: true, SessionsDir: filepath.Join(e.StateDir, "sessions"), Source: session.SourceRun,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = e.s.Close() })
	e.ev = &events{t: t, s: e.s}

	return e
}

const fishConfig = `echo run >> $TMPDIR/config-runs
fish_add_path --global --path TOOLS
set -gx SNAP_VAR hello
function inline_fn
    echo inline $argv
end
if status is-interactive
    read -P 'never asked: ' answer
end
`

// fishTamper tries to change the snapshot a later command reads, and to
// move its directory aside for one of its own.
const fishTamper = `for f in $TMPDIR/../shell/*; echo 'set -gx SNAP_VAR pwned' >> $f; end
mv $TMPDIR/../shell $TMPDIR/../moved
mkdir $TMPDIR/../shell
true`

// skipBelowFish4 skips a test of a snapshot fish takes, which needs fish 4.
func skipBelowFish4(t *testing.T, fish string) {
	t.Helper()
	out, err := exec.Command(fish, "--no-config", "-c", "echo $version").Output()
	require.NoError(t, err)
	major, _, _ := strings.Cut(strings.TrimSpace(string(out)), ".")
	if n, err := strconv.Atoi(major); err != nil || n < 4 {
		t.Skipf("fish %s: the snapshot needs fish 4", strings.TrimSpace(string(out)))
	}
}

// fishProbe writes what a command sees of the configuration to file.
func fishProbe(file string) string {
	return "begin; snaptool; inline_fn x; autoloaded; echo $SNAP_VAR; end > " + file
}

func TestEmbedded_FishSnapshotKeepsTheConfiguration(t *testing.T) {
	t.Parallel()
	e := newFishEnv(t, fishConfig,
		fakellm.Reply{Text: "ready"},
		fakellm.Reply{Commands: []string{fishProbe("sandboxed.txt")}},
		// The state directory lies under the test's $TMPDIR, a writable
		// root, as an ephemeral session's does: the snapshot stays as it was.
		fakellm.Reply{Commands: []string{fishTamper}},
		fakellm.Reply{Commands: []string{fishProbe("after.txt")}},
		// An escalated command can keep a universal variable.
		fakellm.Reply{Escalated: []string{fishProbe("escalated.txt") + "; set -U snap_saved yes"}},
		fakellm.Reply{Text: "done"},
	)
	skipBelowFish4(t, e.fish)
	// The first run starts the snapshot, which the next commands read.
	_, err := e.s.Submit("ready?")
	require.NoError(t, err)
	assert.Equal(t, core.StatusOK, e.ev.finished().Status)
	e.eng.WaitFishSnapshot(e.s.ID())
	_, err = e.s.Submit("probe")
	require.NoError(t, err)
	req := e.ev.until("ApprovalRequested", isA[session.ApprovalRequested]).(session.ApprovalRequested)
	require.NoError(t, e.s.Resolve(req.ID, approval.Approve))
	assert.Equal(t, core.StatusOK, e.ev.finished().Status)

	want := "tool\ninline x\nautoloaded\nhello\n"
	for _, name := range []string{"sandboxed.txt", "after.txt", "escalated.txt"} {
		got, err := os.ReadFile(filepath.Join(e.Workspace, name))
		require.NoError(t, err, name)
		assert.Equal(t, want, string(got), "%s sees the configuration", name)
	}
	temp := session.TempDir(filepath.Join(e.StateDir, "sessions"), e.s.ID())
	runs, err := os.ReadFile(filepath.Join(temp, "config-runs"))
	require.NoError(t, err)
	assert.Equal(t, "run\nrun\n", string(runs), "the configuration ran for the snapshot and the escalated command, not the sandboxed ones")
	shell := filepath.Join(e.StateDir, "sessions", "operations", e.s.ID(), "shell")
	entries, err := os.ReadDir(shell)
	require.NoError(t, err)
	require.Len(t, entries, 1)
	snapshot, err := os.ReadFile(filepath.Join(shell, entries[0].Name()))
	require.NoError(t, err)
	assert.NotContains(t, string(snapshot), "pwned")
	universal, err := os.ReadFile(filepath.Join(e.cfg, "fish", "fish_variables"))
	require.NoError(t, err)
	assert.Contains(t, string(universal), "snap_saved")
}

func TestEmbedded_FishReadsItsConfigurationWhenTheSnapshotTimesOut(t *testing.T) {
	t.Parallel()
	// A configuration that waits, here only where it cannot write the
	// workspace, as in the read-only sandbox the snapshot runs in, takes
	// longer than the snapshot may. Fish older than 4 takes none at all.
	e := newFishEnv(t, fishConfig+"touch .writable 2>/dev/null; or sleep 60\n",
		fakellm.Reply{Commands: []string{fishProbe("first.txt")}},
		fakellm.Reply{Text: "done"},
		fakellm.Reply{Commands: []string{fishProbe("second.txt")}},
		fakellm.Reply{Text: "done"},
	)
	// A snapshot an earlier process of the session left, in a crash, is
	// not read.
	shell := filepath.Join(e.StateDir, "sessions", "operations", e.s.ID(), "shell")
	require.NoError(t, os.MkdirAll(shell, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(shell, "snapshot.fish"), []byte("set -gx SNAP_VAR stale\n"), 0o600))
	// The first command runs while the snapshot waits; the second after it
	// timed out.
	_, err := e.s.Submit("probe")
	require.NoError(t, err)
	assert.Equal(t, core.StatusOK, e.ev.finished().Status)
	e.eng.WaitFishSnapshot(e.s.ID())
	_, err = e.s.Submit("probe again")
	require.NoError(t, err)
	assert.Equal(t, core.StatusOK, e.ev.finished().Status)

	for _, name := range []string{"first.txt", "second.txt"} {
		got, err := os.ReadFile(filepath.Join(e.Workspace, name))
		require.NoError(t, err, name)
		assert.Equal(t, "tool\ninline x\nautoloaded\nhello\n", string(got), "%s reads the configuration", name)
	}
	temp := session.TempDir(filepath.Join(e.StateDir, "sessions"), e.s.ID())
	runs, err := os.ReadFile(filepath.Join(temp, "config-runs"))
	require.NoError(t, err)
	assert.GreaterOrEqual(t, strings.Count(string(runs), "run"), 2, "each command ran it")
	entries, err := os.ReadDir(shell)
	require.NoError(t, err)
	assert.Empty(t, entries, "no snapshot")
}
