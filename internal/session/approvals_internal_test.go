package session

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/run/core"
	"github.com/viktordanov/uah/internal/approval"
)

func TestCanceledApprovalResolution(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	s := Session{out: make(chan core.Event, 1), approvals: make(map[string]pending)}
	reply := make(chan approval.Answer, 1)
	s.onAsk(cmdAsk{ctx: ctx, id: "expired", anytime: true, prompt: approval.Prompt{ComputerUse: true}, reply: reply})
	require.IsType(t, ApprovalRequested{}, <-s.out)
	cancel()
	require.NoError(t, s.onResolve(cmdResolve{id: "expired", answer: approval.Approve}))
	require.Equal(t, approval.Decline, <-reply)
	require.Equal(t, approval.Decline, (<-s.out).(ApprovalResolved).Decision)

	// A hook that finishes after cancellation must not open another prompt.
	s.onAsk(cmdAsk{ctx: ctx, id: "expired hook", anytime: true, reply: reply})
	require.Empty(t, s.out)
	require.Equal(t, approval.Decline, <-reply)

	// A new rule, unlike a desktop reset, withdraws a prompt as allowed.
	allowed, allow := context.WithCancelCause(t.Context())
	s.onAsk(cmdAsk{ctx: allowed, id: "rule", anytime: true, reply: reply})
	require.IsType(t, ApprovalRequested{}, <-s.out)
	allow(approval.ErrNowAllowed)
	require.NoError(t, s.onResolve(cmdResolve{id: "rule", answer: approval.Decline}))
	require.Equal(t, approval.Approve, <-reply)
	require.Equal(t, approval.Approve, (<-s.out).(ApprovalResolved).Decision)
}

func TestComputerGrantFiles(t *testing.T) {
	dir := t.TempDir()
	s := Session{computerDir: dir}
	app := approval.ComputerAccess{ID: "com.test.App", Always: true}
	path := filepath.Join(dir, app.ID+".allow")
	require.NoError(t, os.WriteFile(path+".other", []byte(grantRecord(app)), 0600))
	require.NoError(t, os.Symlink(path+".other", path))
	assert.Empty(t, s.computerGrant(app))
	require.NoError(t, os.Remove(path))
	require.NoError(t, os.Link(path+".other", path))
	assert.Empty(t, s.computerGrant(app), "a second name could change the saved decision")
	require.NoError(t, os.Remove(path))
	require.NoError(t, os.WriteFile(path, []byte(grantRecord(app)+strings.Repeat("x", 4096)), 0600))
	assert.Empty(t, s.computerGrant(app))
	require.NoError(t, os.Remove(path))
	require.NoError(t, syscall.Mkfifo(path, 0600))
	done := make(chan approval.Answer, 1)
	go func() { done <- s.computerGrant(app) }()
	select {
	case answer := <-done:
		require.Empty(t, answer)
	case <-time.After(time.Second):
		f, err := os.OpenFile(path, os.O_RDWR, 0)
		require.NoError(t, err)
		_ = f.Close()
		t.Fatal("grant lookup blocked on FIFO")
	}
}

func TestClearBlocksStartingDesktopGrant(t *testing.T) {
	app := approval.ComputerAccess{ID: "com.test.App", Session: true}
	s := Session{state: StateStarting, out: make(chan core.Event, 4), approvals: make(map[string]pending),
		computerApps: map[string]string{app.ID: grantRecord(app)}}
	reply := make(chan approval.Answer, 1)
	ask := cmdAsk{ctx: t.Context(), id: "desktop", prompt: approval.Prompt{ComputerUse: true, ComputerAccess: app}, reply: reply}
	s.onAsk(ask)
	require.Equal(t, approval.ApproveAppSession, <-reply)
	s.onClear()
	s.onAsk(ask)
	require.Equal(t, approval.Decline, <-reply)
	s.state = StateRunning
	s.onAsk(ask)
	require.Equal(t, approval.Decline, <-reply)
	s.acceptClear(s.clearID)
	s.onAsk(ask)
	require.Equal(t, approval.ApproveAppSession, <-reply)
}

func TestCanceledScriptSkipsAutoDecision(t *testing.T) {
	s := Session{interactive: true}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	answer := s.askFunc(false)(ctx, approval.Prompt{ComputerUse: true, ScriptDecision: func(context.Context) approval.Answer {
		t.Fatal("started a canceled script review")

		return approval.Approve
	}})
	require.Equal(t, approval.Decline, answer)
}
