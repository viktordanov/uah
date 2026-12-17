package session_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/session"
)

type gatedInputEngine struct {
	*fakeEngine
	jobs chan liveJob
}

type gatedInputRun struct {
	engine.Run
	jobs chan liveJob
}

type liveJob struct {
	ctx     context.Context
	text    string
	release chan error
}

func (e gatedInputEngine) Start(ctx context.Context, req core.Request, opts engine.Options, sink core.Sink) (engine.Run, error) {
	r, err := e.fakeEngine.Start(ctx, req, opts, sink)
	if err != nil {
		return nil, err
	}

	return gatedInputRun{r, e.jobs}, nil
}

func (r gatedInputRun) TurnReady(string)                       {}
func (r gatedInputRun) ReserveClear()                          {}
func (r gatedInputRun) ReserveAfterTool([]core.UserInput) bool { return false }
func (r gatedInputRun) WithdrawAfterTool(string)               {}

func (r gatedInputRun) PrepareLive(ctx context.Context, in *core.UserInput, _ string) func() error {
	text := "clear"
	if in != nil {
		text = in.Text
		if text == "prime" {
			return func() error { return r.Send(*in) }
		}
	}
	job := liveJob{ctx, text, make(chan error, 1)}
	r.jobs <- job
	select {
	case err := <-job.release:
		if err != nil {
			return func() error { return err }
		}
	case <-ctx.Done():
		// Still return a batch. A stale completion must never deliver it.
	}

	return func() error {
		if err := r.Send(core.UserInput{ID: "note-" + text, Text: "prepared " + text, Role: core.RoleDeveloper}); err != nil {
			return err
		}
		if in == nil {
			return nil
		}

		return r.Send(*in)
	}
}

func liveHarness(t *testing.T, dir string, interactive bool) (*harness, *fakeRun, <-chan liveJob) {
	t.Helper()
	e := gatedInputEngine{newFakeEngine(fakeCaps{LiveInput: true}), make(chan liveJob, 8)}
	s, err := session.Open(t.Context(), e, session.Options{
		Settings: settings(), Interactive: interactive, SessionsDir: dir, Source: session.SourceTUI,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	h := &harness{t: t, eng: e.fakeEngine, s: s}
	_, err = s.Submit("initial")
	require.NoError(t, err)
	run := h.nextRun()
	h.until(isType[session.InputDelivered])
	// Wait for onStarted even if the fake runner echoed "initial" early.
	_, err = s.SteerNow("prime")
	require.NoError(t, err)
	h.until(isType[session.InputDelivered])

	return h, run, e.jobs
}

func receiveLive[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(5 * time.Second):
		t.Fatal("live preparation blocked the session")
		var zero T

		return zero
	}
}

func liveCall(f func() error) <-chan error {
	done := make(chan error, 1)
	go func() { done <- f() }()

	return done
}

func liveSteer(s *session.Session, text string) <-chan error {
	return liveCall(func() error {
		_, err := s.SteerNow(text)
		return err
	})
}

func TestSession_ClearBetweenStartupSteers(t *testing.T) {
	e := gatedInputEngine{newFakeEngine(fakeCaps{LiveInput: true}), make(chan liveJob, 8)}
	e.gate = make(chan struct{})
	s, err := session.Open(t.Context(), e, session.Options{Settings: settings(), Interactive: true})
	require.NoError(t, err)
	defer s.Close()
	_, err = s.Submit("initial")
	require.NoError(t, err)
	_, err = s.SteerNow("before")
	require.NoError(t, err)
	require.NoError(t, s.Clear())
	_, err = s.SteerNow("after")
	require.NoError(t, err)
	close(e.gate)
	run := receiveLive(t, e.started)
	for _, want := range []string{"before", "clear", "after"} {
		job := receiveLive(t, e.jobs)
		require.Equal(t, want, job.text)
		job.release <- nil
	}
	run.finish(core.StatusOK)
}

func TestSession_LivePreparationOrdered(t *testing.T) {
	dir := t.TempDir()
	h, run, jobs := liveHarness(t, dir, true)
	require.NoError(t, receiveLive(t, liveSteer(h.s, "first")))
	job := receiveLive(t, jobs)
	require.Equal(t, "first", job.text)
	require.NoError(t, receiveLive(t, liveCall(h.s.Clear)))
	require.NoError(t, receiveLive(t, liveSteer(h.s, "second")))
	queuedOnDisk(t, dir, h.s.ID(), "first", "second")

	// Resolve an approval and stream a run event while the first job waits.
	answer := make(chan approval.Answer, 1)
	go func() { answer <- run.opts.Ask(t.Context(), approval.Prompt{Command: "during"}) }()
	prompt := h.until(isType[session.ApprovalRequested]).(session.ApprovalRequested)
	require.NoError(t, h.s.Resolve(prompt.ID, approval.Approve))
	assert.Equal(t, approval.Approve, receiveLive(t, answer))
	run.sink(core.TurnStarted{At: time.Now(), Turn: 1})
	h.until(isType[core.TurnStarted])
	select {
	case <-jobs:
		t.Fatal("second batch started before first was delivered")
	default:
	}
	job.release <- nil
	job = receiveLive(t, jobs)
	require.Equal(t, "clear", job.text)
	job.release <- nil
	job = receiveLive(t, jobs)
	require.Equal(t, "second", job.text)
	job.release <- nil
	h.until(isType[session.InputDelivered])
	h.until(isType[session.InputDelivered])
	run.finish(core.StatusOK)
	h.until(isType[session.Idle])
	assert.Equal(t, []string{"prime", "prepared first", "first", "prepared clear", "prepared second", "second"}, texts(run.sent))
	queuedOnDisk(t, dir, h.s.ID())
}

func TestSession_LivePreparationFallback(t *testing.T) {
	for _, action := range []string{"failure", "end", "interrupt", "close"} {
		t.Run(action, func(t *testing.T) {
			dir := t.TempDir()
			h, run, jobs := liveHarness(t, dir, false)
			done := liveSteer(h.s, "pending")
			job := receiveLive(t, jobs)
			_, err := h.s.Submit("later")
			require.NoError(t, err)
			select {
			case <-done:
				t.Fatal("noninteractive steer returned before delivery")
			default:
			}
			switch action {
			case "failure":
				job.release <- errNotLive
			case "end":
				run.finish(core.StatusOK)
			case "interrupt":
				require.NoError(t, receiveLive(t, liveCall(h.s.Interrupt)))
				h.until(isType[session.Idle])
				n, err := h.s.SteerQueued()
				require.NoError(t, err)
				assert.Equal(t, 2, n)
			case "close":
				require.NoError(t, receiveLive(t, liveCall(h.s.Close)))
			}
			receiveLive(t, job.ctx.Done())
			if err := receiveLive(t, done); err != nil {
				require.Equal(t, "close", action)
				require.ErrorIs(t, err, session.ErrClosed)
			}
			if action == "close" {
				queuedOnDisk(t, dir, h.s.ID(), "pending", "later")
			} else {
				next := h.nextRun()
				assert.Equal(t, []string{"pending", "later"}, texts(next.req.Messages))
				next.finish(core.StatusOK)
				h.until(isType[session.Idle])
			}
			assert.Equal(t, []string{"prime"}, texts(run.sent), "no stale or partial delivery")
		})
	}
}

// The coordinator already began the response when the session received
// ToolFinished. Keep the entire batch withdrawable, in its original order.
func TestSession_LivePreparationAfterToolBusy(t *testing.T) {
	h, run, jobs := liveHarness(t, t.TempDir(), true)
	run.sink(core.ToolCalled{At: time.Now(), CallID: "busy", Name: "shell"})
	h.until(isType[core.ToolCalled])
	first, err := h.s.Send("first", session.SendAfterTool)
	require.NoError(t, err)
	_, err = h.s.Send("second", session.SendAfterTool)
	require.NoError(t, err)
	run.sink(core.ToolFinished{At: time.Now(), CallID: "busy", Name: "shell", OK: true})
	h.until(isType[core.ToolFinished])
	taken, err := h.s.Withdraw(first.ID)
	require.NoError(t, err)
	require.True(t, taken)
	run.finish(core.StatusOK)
	next := h.nextRun()
	assert.Equal(t, []string{"second"}, texts(next.req.Messages))
	assert.Empty(t, jobs)
	next.finish(core.StatusOK)
	h.until(isType[session.Idle])
}

// Withdrawing a waiting job leaves the active preparation alone. Taking
// back the active job cancels its worker and immediately advances to the
// next job. A stale completion must not send its notes or its user text.
func TestSession_LivePreparationWithdraw(t *testing.T) {
	dir := t.TempDir()
	h, run, jobs := liveHarness(t, dir, true)
	active, err := h.s.SteerNow("active")
	require.NoError(t, err)
	first := receiveLive(t, jobs)
	queued, err := h.s.SteerNow("queued")
	require.NoError(t, err)
	require.NoError(t, h.s.Clear())
	_, err = h.s.SteerNow("kept")
	require.NoError(t, err)
	withdraw := func(id string) {
		t.Helper()
		ok, err := h.s.Withdraw(id)
		require.NoError(t, err)
		require.True(t, ok)
		h.until(isType[session.InputWithdrawn])
		ok, err = h.s.Withdraw(id)
		require.NoError(t, err)
		assert.False(t, ok)
	}
	withdraw(queued.ID)
	assert.NoError(t, first.ctx.Err())
	queuedOnDisk(t, dir, h.s.ID(), "active", "kept")
	withdraw(active.ID)
	receiveLive(t, first.ctx.Done())
	next := receiveLive(t, jobs)
	require.Equal(t, "clear", next.text)
	next.release <- nil
	kept := receiveLive(t, jobs)
	require.Equal(t, "kept", kept.text)
	kept.release <- nil
	h.until(isType[session.InputDelivered])
	run.finish(core.StatusOK)
	h.until(isType[session.Idle])
	assert.Equal(t, []string{"prime", "prepared clear", "prepared kept", "kept"}, texts(run.sent))
	queuedOnDisk(t, dir, h.s.ID())
}

func TestSession_LivePreparationWithdrawCaller(t *testing.T) {
	h, run, jobs := liveHarness(t, t.TempDir(), false)
	done := liveSteer(h.s, "withdraw me")
	job := receiveLive(t, jobs)
	queued := h.until(isType[session.InputQueued]).(session.InputQueued)
	ok, err := h.s.Withdraw(queued.Input.ID)
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, receiveLive(t, done))
	receiveLive(t, job.ctx.Done())
	run.finish(core.StatusOK)
	h.until(isType[session.Idle])
	assert.Equal(t, []string{"prime"}, texts(run.sent))
}
