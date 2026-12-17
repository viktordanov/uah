package embedded

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/mcp"
	"github.com/viktordanov/uah/internal/review"
	"github.com/viktordanov/uah/internal/sandbox"
)

func pinned(t *testing.T, path string) review.FileEvidence {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(path)
	require.NoError(t, err)
	data, err := os.ReadFile(resolved)
	require.NoError(t, err)
	sum := sha256.Sum256(data)

	return review.FileEvidence{Path: path, Resolved: resolved, Hash: hex.EncodeToString(sum[:])}
}

// TestApprovedCommandEvidence: the check at submission refuses a command
// whose reviewed file changed, moved, or now resolves elsewhere, and
// passes an unchanged one.
func TestApprovedCommandEvidence(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "task.sh")
	other := filepath.Join(dir, "other.sh")
	link := filepath.Join(dir, "link.sh")
	write := func(path, text string) { require.NoError(t, os.WriteFile(path, []byte(text), 0o600)) }
	computer := mcp.NewComputer(t.Context(), "test", nil, nil)
	defer computer.Close()
	record := func(files ...review.FileEvidence) *approvedCommand {
		return &approvedCommand{generation: computer.Generation(), script: computer.NewCommand("sh task.sh"), evidence: files}
	}

	write(script, "echo safe\n")
	ev := pinned(t, script)
	require.NoError(t, record(ev).check(0), "unchanged")

	write(script, "echo changed\n")
	require.ErrorIs(t, record(ev).check(0), errScriptChanged, "changed content")

	write(script, "echo safe\n")
	write(other, "echo safe\n")
	require.NoError(t, os.Symlink(script, link))
	ev = pinned(t, link)
	require.NoError(t, record(ev).check(0))
	require.NoError(t, os.Remove(link))
	require.NoError(t, os.Symlink(other, link))
	require.ErrorIs(t, record(ev).check(0), errScriptChanged, "a retargeted symlink, even to the same content")

	require.NoError(t, os.Remove(script))
	require.ErrorIs(t, record(pinned(t, other), review.FileEvidence{Path: script, Resolved: script, Hash: ev.Hash}).check(0), errScriptChanged, "a missing file")

	require.ErrorIs(t, record(pinned(t, other)).check(1), errDesktopChanged, "a mode change")

	ev = pinned(t, other)
	require.NoError(t, os.Remove(other))
	require.NoError(t, syscall.Mkfifo(other, 0o600))
	require.ErrorIs(t, record(ev).check(0), errScriptChanged, "a FIFO in its place, without blocking")
}

// TestYoloScriptHasNoEvidence: an approval without a reviewer pins no
// files, and its check passes.
func TestYoloScriptHasNoEvidence(t *testing.T) {
	c := newCommands(t.Context(), 0)
	c.computer = mcp.NewComputer(t.Context(), "test", nil, nil)
	defer c.computer.Close()
	c.askScript = func(ctx context.Context, p approval.Prompt) approval.Answer { return approval.Approve }
	mode := &modeCell{mode: approval.ModeYolo}
	ctx := c.requestScript(t.Context(), mode)
	approved, reason := c.approveScript(ctx, "sh task.sh", "test", `{}`, "", false, mode)
	require.Empty(t, reason)
	require.Empty(t, approved.evidence)
	require.NoError(t, approved.check(0))
}

// TestReviewReader: read_file reads through the reviewer's sandbox, so a
// directory it hides stays hidden; a file past the cap is not read.
func TestReviewReader(t *testing.T) {
	ws := t.TempDir()
	hidden := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(ws, "task.sh"), []byte("echo hi\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(hidden, "secret"), []byte("token\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(ws, "big"), []byte(strings.Repeat("x", maxReviewOutput+1)), 0o600))
	policy := sandbox.Policy{Mode: sandbox.ReadOnly, Workspace: ws, TempDir: t.TempDir(), Hidden: []string{hidden}}
	if _, err := policy.Wrap([]string{"/bin/sh"}); err != nil {
		t.Skipf("no sandbox here: %v", err)
	}
	shell, err := sandbox.Shell(t.TempDir(), policy, sandbox.EnvPolicy{}, "/bin/sh")
	require.NoError(t, err)
	read := reviewReader(shell, ws)

	asked, resolved, data, err := read(t.Context(), "task.sh")
	require.NoError(t, err)
	require.Equal(t, filepath.Join(ws, "task.sh"), asked)
	require.Equal(t, pinned(t, asked).Resolved, resolved)
	require.Equal(t, "echo hi\n", string(data))

	// link/.. follows the link's target, as the shell does.
	other := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(other, "sub"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(other, "task.sh"), []byte("echo other\n"), 0o600))
	require.NoError(t, os.Symlink(filepath.Join(other, "sub"), filepath.Join(ws, "link")))
	_, resolved, data, err = read(t.Context(), "link/../task.sh")
	require.NoError(t, err)
	require.Equal(t, pinned(t, filepath.Join(other, "task.sh")).Resolved, resolved)
	require.Equal(t, "echo other\n", string(data))

	_, _, _, err = read(t.Context(), filepath.Join(hidden, "secret"))
	require.Error(t, err, "the sandbox hides it from read_file as from the reviewer's commands")

	_, _, _, err = read(t.Context(), "big")
	require.ErrorIs(t, err, review.ErrFileTooLarge)
}

// TestRequestScriptsSnapshotOnce: a response's Bash calls request desktop
// access under the mode it arrived in, even if the mode changes while
// their decisions start.
func TestRequestScriptsSnapshotOnce(t *testing.T) {
	c := newCommands(t.Context(), 0)
	c.computer = mcp.NewComputer(t.Context(), "test", nil, nil)
	defer c.computer.Close()
	mode := &modeCell{mode: approval.ModeWorkspace}
	_, before := mode.snapshot()
	mark := c.requestScripts(mode)
	mode.set(approval.ModeYolo)
	request, ok := scriptRequestOf(mark(t.Context()))
	require.True(t, ok)
	require.Equal(t, before, request.revision)
}
