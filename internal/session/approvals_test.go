package session_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/session"
)

func newInteractive(t *testing.T) *harness {
	t.Helper()
	return interactiveWithComputerDir(t, "")
}

func interactiveWithComputerDir(t *testing.T, dir string) *harness {
	t.Helper()
	eng := newFakeEngine(fakeCaps{})
	s, err := session.Open(context.Background(), eng, session.Options{Settings: settings(), Interactive: true, ComputerDir: dir})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	h := &harness{t: t, eng: eng, s: s}
	h.until(isType[session.SessionOpened])

	return h
}

func TestSession_ComputerGrants(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "permissions")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	app := approval.ComputerAccess{ID: "com.vivaldi.Vivaldi", Session: true, Always: true}
	other := approval.ComputerAccess{ID: "com.apple.Notes", Session: true, Always: true}
	start := func() (*harness, approval.Ask) {
		h := interactiveWithComputerDir(t, dir)
		_, err := h.s.Submit("start")
		require.NoError(t, err)
		return h, h.nextRun().opts.Ask
	}
	h, ask := start()
	prompt := func(app approval.ComputerAccess) approval.Prompt {
		return approval.Prompt{ComputerUse: true, ComputerAccess: app, Command: "Read app"}
	}
	decide := func(app approval.ComputerAccess, answer approval.Answer) {
		t.Helper()
		result := make(chan approval.Answer, 1)
		go func() { result <- ask(ctx, prompt(app)) }()
		req := h.until(isType[session.ApprovalRequested]).(session.ApprovalRequested)
		require.Equal(t, app, req.ComputerAccess)
		require.NoError(t, h.s.Resolve(req.ID, answer))
		require.Equal(t, answer, <-result)
	}
	invalid := app
	invalid.ID = "../Notes"
	require.Equal(t, approval.Decline, ask(ctx, prompt(invalid)))
	decide(app, approval.Decline)
	decide(app, approval.Approve)
	decide(app, approval.ApproveAppSession)
	require.Equal(t, approval.ApproveAppSession, ask(ctx, prompt(app)))
	warned := app
	warned.Warning = "New warning"
	decide(warned, approval.ApproveAppSession)
	require.Equal(t, approval.ApproveAppSession, ask(ctx, prompt(warned)))
	decide(app, approval.Decline)
	other.Warning = "Existing warning"
	decide(other, approval.ApproveAppAlways)
	h, ask = start()
	decide(app, approval.Decline)
	require.Equal(t, approval.ApproveAppAlways, ask(ctx, prompt(other)))
	warned = other
	warned.Warning = "Changed warning"
	decide(warned, approval.Decline)
	restricted := other
	restricted.Always = false
	decide(restricted, approval.Decline)
	require.NoError(t, os.Remove(filepath.Join(dir, other.ID+".allow")))
	decide(other, approval.Decline)
}

// TestSession_AskAnytimeOutlivesTheRun keeps an AskAnytime prompt open when
// the run ends and asks one while the session is idle, while the run's own
// prompts end with it.
func TestSession_AskAnytimeOutlivesTheRun(t *testing.T) {
	h := newInteractive(t)
	_, err := h.s.Submit("hello")
	require.NoError(t, err)
	run := h.nextRun()
	require.NotNil(t, run.opts.AskAnytime)

	during := make(chan approval.Answer, 1)
	go func() { during <- run.opts.AskAnytime(context.Background(), approval.Prompt{Command: "during"}) }()
	first := h.until(isType[session.ApprovalRequested]).(session.ApprovalRequested)
	run.finish(core.StatusOK)
	h.until(isType[session.Idle])

	after := make(chan approval.Answer, 1)
	go func() { after <- run.opts.AskAnytime(context.Background(), approval.Prompt{Command: "after"}) }()
	second := h.until(isType[session.ApprovalRequested]).(session.ApprovalRequested)
	assert.Equal(t, "after", second.Command)
	require.NoError(t, h.s.Resolve(first.ID, approval.Approve))
	require.NoError(t, h.s.Resolve(second.ID, approval.Decline))
	assert.Equal(t, approval.Approve, <-during, "the prompt stayed open after the run ended")
	assert.Equal(t, approval.Decline, <-after)

	assert.Equal(t, approval.Decline, run.opts.Ask(context.Background(), approval.Prompt{Command: "late"}), "a run's own prompt is declined once it ended")
}

// TestSession_AskAnytimeEndsWithItsContext declines an open prompt whose
// context ends.
func TestSession_AskAnytimeEndsWithItsContext(t *testing.T) {
	h := newInteractive(t)
	_, err := h.s.Submit("hello")
	require.NoError(t, err)
	run := h.nextRun()
	run.finish(core.StatusOK)
	h.until(isType[session.Idle])

	ctx, cancel := context.WithCancel(context.Background())
	answer := make(chan approval.Answer, 1)
	go func() { answer <- run.opts.AskAnytime(ctx, approval.Prompt{Command: "x"}) }()
	req := h.until(isType[session.ApprovalRequested]).(session.ApprovalRequested)
	cancel()
	resolved := h.until(isType[session.ApprovalResolved]).(session.ApprovalResolved)

	assert.Equal(t, req.ID, resolved.ID)
	assert.Equal(t, approval.Decline, <-answer)
}
