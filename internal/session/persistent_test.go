package session_test

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uagent/core"

	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/persistent"
	"github.com/viktordanov/uah/internal/session"
)

// fakeModes gives gpt-6.3-astra a persistent mode and the other models
// none; their default is low.
type fakeModes struct{ refresh time.Duration }

func (f fakeModes) Mode(model string) (persistent.Mode, bool) {
	if model != "gpt-6.3-astra" {
		return persistent.Mode{}, false
	}

	return persistent.Mode{Instructions: "KEEP GOING", Budget: &persistent.Budget{
		Instructions: "BUDGET", DeadlineTemplate: "The task deadline is {{ deadline }}.", Duration: 24 * time.Hour, Refresh: f.refresh,
	}}, true
}

func (fakeModes) Fallback(string) string { return "low" }

func openModes(t *testing.T, caps fakeCaps, opts session.Options) *harness {
	t.Helper()
	eng := newFakeEngine(caps)
	if opts.Settings.Model == "" {
		opts.Settings = settings()
		opts.Settings.Model, opts.Settings.Effort = "gpt-6.3-astra", session.EffortPersistent
	}
	if opts.Persistent == nil {
		opts.Persistent = fakeModes{refresh: 12 * time.Hour}
	}
	s, err := session.Open(context.Background(), eng, opts)
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	h := &harness{t: t, eng: eng, s: s}
	h.until(isType[session.SessionOpened])

	return h
}

// runWith submits text, returns the run, and finishes it once the test
// is done with it.
func (h *harness) runWith(text string) *fakeRun {
	h.t.Helper()
	_, err := h.s.Submit(text)
	require.NoError(h.t, err)

	return h.nextRun()
}

func (h *harness) finishRun(r *fakeRun) {
	h.t.Helper()
	r.finish(core.StatusOK)
	h.until(isType[session.Idle])
}

// kindsOf are the persistent-mode messages among the inputs, which all go
// as developer messages.
func kindsOf(ins []core.UserInput) []persistent.Kind {
	var out []persistent.Kind
	for _, in := range ins {
		if k, _ := persistent.Parse(in.Text); k != persistent.KindNone && in.Role == core.RoleDeveloper {
			out = append(out, k)
		}
	}

	return out
}

// TestPersistent_LiveChange: turning the effort off and on during a run
// sends the run the removal notices, then the instructions and a budget
// that started with the run.
func TestPersistent_LiveChange(t *testing.T) {
	h := openModes(t, fakeCaps{LiveInput: true, LiveEffort: true}, session.Options{})
	run := h.runWith("work")
	assert.Equal(t, []persistent.Kind{persistent.KindMode, persistent.KindBudget}, kindsOf(run.req.Messages))
	assert.Equal(t, "<persistent_mode>\nKEEP GOING\n</persistent_mode>", run.req.Messages[0].Text, "no replacement notice on a fresh history")

	s := settings()
	s.Model, s.Effort = "gpt-6.3-astra", "high"
	applied, err := h.s.SetSettings(s)
	require.NoError(t, err)
	assert.Equal(t, session.AppliedLive, applied)
	assert.Equal(t, []persistent.Kind{persistent.KindRemoved, persistent.KindBudgetOff}, kindsOf(run.sent))

	s.Effort = session.EffortPersistent
	_, err = h.s.SetSettings(s)
	require.NoError(t, err)
	assert.Equal(t, []persistent.Kind{persistent.KindRemoved, persistent.KindBudgetOff, persistent.KindMode, persistent.KindBudget}, kindsOf(run.sent))
	h.finishRun(run)

	next := h.runWith("more")
	assert.Equal(t, []persistent.Kind{persistent.KindBudget}, kindsOf(next.req.Messages), "the instructions hold")
	h.finishRun(next)
}

// TestPersistent_Renewal: a run that outlasts the refresh interval gets a
// renewed deadline, again each interval, and none after it ends.
func TestPersistent_Renewal(t *testing.T) {
	h := openModes(t, fakeCaps{LiveInput: true}, session.Options{Persistent: fakeModes{refresh: 20 * time.Millisecond}})
	run := h.runWith("work")
	h.until(func(e core.Event) bool {
		m, ok := e.(core.DeveloperMessage)
		k, _ := persistent.Parse(m.Text)

		return ok && k == persistent.KindRenewal
	})
	h.until(func(e core.Event) bool {
		m, ok := e.(core.DeveloperMessage)
		k, _ := persistent.Parse(m.Text)

		return ok && k == persistent.KindRenewal
	})
	h.finishRun(run)
	n := len(run.sent)
	time.Sleep(60 * time.Millisecond)
	assert.Len(t, run.sent, n, "no renewal after the run")
	assert.Contains(t, run.sent[0].Text, "This replaces the previous task deadline.")
}

// TestPersistent_RunThatTakesNoInput: a message a run never recorded goes
// again with the next run.
func TestPersistent_RunThatTakesNoInput(t *testing.T) {
	h := openModes(t, fakeCaps{LiveEffort: true}, session.Options{})
	run := h.runWith("work")
	s := settings()
	s.Model, s.Effort = "gpt-6.3-astra", "high"
	_, err := h.s.SetSettings(s)
	require.NoError(t, err)
	h.finishRun(run)

	next := h.runWith("more")
	assert.Equal(t, []persistent.Kind{persistent.KindRemoved, persistent.KindBudgetOff}, kindsOf(next.req.Messages))
	h.finishRun(next)
}

// TestPersistent_Subagent: a subagent never runs the mode: it runs at the
// model's default, and says so.
func TestPersistent_Subagent(t *testing.T) {
	s := settings()
	s.Model, s.Effort = "gpt-6.3-astra", session.EffortPersistent
	h := openModes(t, fakeCaps{}, session.Options{Settings: s, Source: session.SourceSubagent})
	run := h.runWith("work")
	assert.Equal(t, "low", run.req.Effort)
	assert.Empty(t, kindsOf(run.req.Messages))
	h.finishRun(run)
}

// TestPersistent_InheritedFork: a fork of a parent in persistent mode turns
// off the instructions its copied history may hold.
func TestPersistent_InheritedFork(t *testing.T) {
	s := settings()
	s.Model, s.Effort = "gpt-6.3-astra", session.EffortPersistent
	h := openModes(t, fakeCaps{}, session.Options{Settings: s, Source: session.SourceSubagent, InheritsPersistent: true})
	run := h.runWith("work")
	assert.Equal(t, []persistent.Kind{persistent.KindRemoved, persistent.KindBudgetOff}, kindsOf(run.req.Messages))
	h.finishRun(run)

	next := h.runWith("more")
	assert.Empty(t, kindsOf(next.req.Messages), "said once")
	h.finishRun(next)
}

// TestPersistent_ModelWithoutTheMode: a model without the mode runs at its
// default.
func TestPersistent_ModelWithoutTheMode(t *testing.T) {
	h := openModes(t, fakeCaps{}, session.Options{})
	s := settings()
	s.Effort = session.EffortPersistent
	_, err := h.s.SetSettings(s)
	require.NoError(t, err)
	n := h.until(isType[session.Notice]).(session.Notice)
	assert.Equal(t, "gpt-6-sol does not list effort persistent: it runs at low, its default", n.Message)
	run := h.runWith("work")
	assert.Equal(t, "low", run.req.Effort)
	assert.Empty(t, kindsOf(run.req.Messages), "nothing was on")
	h.finishRun(run)
}

// TestPersistent_Rewind: a rewind may cut the messages, so the next run
// says them again, the instructions with Codex's replacement notice.
func TestPersistent_Rewind(t *testing.T) {
	eng := &rewindingEngine{fakeEngine: newFakeEngine(fakeCaps{})}
	s := settings()
	s.Model, s.Effort = "gpt-6.3-astra", session.EffortPersistent
	sess, err := session.Open(context.Background(), eng, session.Options{Settings: s, Persistent: fakeModes{refresh: time.Hour}})
	require.NoError(t, err)
	t.Cleanup(func() { _ = sess.Close() })
	h := &harness{t: t, eng: eng.fakeEngine, s: sess}

	in, err := sess.Submit("first")
	require.NoError(t, err)
	h.finishRun(h.nextRun())
	require.NoError(t, sess.Rewind(in.ID))

	next := h.runWith("first, edited")
	assert.Equal(t, []persistent.Kind{persistent.KindMode, persistent.KindBudget}, kindsOf(next.req.Messages))
	assert.True(t, strings.HasPrefix(next.req.Messages[0].Text, "<persistent_mode>\n"+persistent.ReplacementNotice), next.req.Messages[0].Text)
	h.finishRun(next)
}

// switchableModes is fakeModes whose model can lose the mode, as after a
// refresh of its list.
type switchableModes struct {
	fakeModes

	off *atomic.Bool
}

func (m switchableModes) Mode(model string) (persistent.Mode, bool) {
	if m.off.Load() {
		return persistent.Mode{}, false
	}

	return m.fakeModes.Mode(model)
}

// TestPersistent_ModeGoneBeforeARun: when the model loses the mode between
// runs, the next run goes at the fallback effort, says so, and turns the
// messages off; it never goes at persistent without them.
func TestPersistent_ModeGoneBeforeARun(t *testing.T) {
	off := &atomic.Bool{}
	h := openModes(t, fakeCaps{}, session.Options{Persistent: switchableModes{fakeModes: fakeModes{refresh: time.Hour}, off: off}})
	h.finishRun(h.runWith("work"))
	off.Store(true)
	next := h.runWith("more")
	assert.Equal(t, "low", next.req.Effort)
	assert.Equal(t, []persistent.Kind{persistent.KindRemoved, persistent.KindBudgetOff}, kindsOf(next.req.Messages))
	h.finishRun(next)
}

// TestPersistent_LiveBudgetFromTheRunsStart: turning the mode on during a
// run gives a budget from the run's start, as Codex's turn, not from the
// switch; and the history flag that a fork reads stays set after the mode
// turns off.
func TestPersistent_LiveBudgetFromTheRunsStart(t *testing.T) {
	s := settings()
	s.Model, s.Effort = "gpt-6.3-astra", "high"
	h := openModes(t, fakeCaps{LiveInput: true, LiveEffort: true}, session.Options{Settings: s})
	before := time.Now()
	run := h.runWith("work")
	assert.False(t, run.opts.Settings().PersistentHistory)
	time.Sleep(1100 * time.Millisecond)
	s.Effort = session.EffortPersistent
	_, err := h.s.SetSettings(s)
	require.NoError(t, err)
	require.Equal(t, []persistent.Kind{persistent.KindMode, persistent.KindBudget}, kindsOf(run.sent))
	budget := run.sent[1].Text
	early, late := persistent.FormatDeadline(before.Add(24*time.Hour)), persistent.FormatDeadline(before.Add(24*time.Hour+time.Second))
	assert.True(t, strings.HasSuffix(budget, early+".") || strings.HasSuffix(budget, late+"."), budget)

	s.Effort = "high"
	_, err = h.s.SetSettings(s)
	require.NoError(t, err)
	assert.True(t, run.opts.Settings().PersistentHistory, "the history still holds the instructions")
	h.finishRun(run)
}

// twoModels gives gpt-6.3-astra the fake mode and gpt-7 another with its
// own budget; gpt-8 has the mode without a budget.
type twoModels struct{ fakeModes }

func (m twoModels) Mode(model string) (persistent.Mode, bool) {
	switch model {
	case "gpt-7":
		return persistent.Mode{Instructions: "KEEP GOING", Budget: &persistent.Budget{
			Instructions: "OTHER BUDGET", DeadlineTemplate: "Done by {{ deadline }}.", Duration: 2 * time.Hour, Refresh: time.Hour,
		}}, true
	case "gpt-8":
		return persistent.Mode{Instructions: "KEEP GOING"}, true
	}

	return m.fakeModes.Mode(model)
}

// TestPersistent_LiveModelSwitch: a live switch between models with the
// mode sends the new model's budget, or ends the budget on a model without
// one.
func TestPersistent_LiveModelSwitch(t *testing.T) {
	h := openModes(t, fakeCaps{LiveInput: true, LiveEffort: true, LiveModel: true}, session.Options{Persistent: twoModels{fakeModes{refresh: time.Hour}}})
	run := h.runWith("work")
	s := settings()
	s.Model, s.Effort = "gpt-7", session.EffortPersistent
	_, err := h.s.SetSettings(s)
	require.NoError(t, err)
	require.Equal(t, []persistent.Kind{persistent.KindBudget}, kindsOf(run.sent), "the same instructions; the new budget")
	assert.Contains(t, run.sent[0].Text, "OTHER BUDGET")

	s.Model = "gpt-8"
	_, err = h.s.SetSettings(s)
	require.NoError(t, err)
	assert.Equal(t, []persistent.Kind{persistent.KindBudget, persistent.KindBudgetOff}, kindsOf(run.sent))
	h.finishRun(run)
}

// TestPersistent_ChangeWhileStarting: a change made while the run was
// starting does not reach the run at once, so no message goes for it; the
// next live change brings it to the run with its messages.
func TestPersistent_ChangeWhileStarting(t *testing.T) {
	s := settings()
	s.Model, s.Effort = "gpt-6.3-astra", "high"
	eng := newFakeEngine(fakeCaps{LiveInput: true, LiveEffort: true, LiveAdaptive: true})
	eng.gate = make(chan struct{})
	sess, err := session.Open(context.Background(), eng, session.Options{Settings: s, Persistent: fakeModes{refresh: time.Hour}})
	require.NoError(t, err)
	t.Cleanup(func() { _ = sess.Close() })
	h := &harness{t: t, eng: eng, s: sess}
	_, err = sess.Submit("work")
	require.NoError(t, err)
	s.Effort = session.EffortPersistent
	applied, err := sess.SetSettings(s)
	require.NoError(t, err)
	assert.Equal(t, session.AppliedNextRun, applied, "the run is still starting")
	close(eng.gate)
	run := h.nextRun()
	assert.Empty(t, kindsOf(run.req.Messages))
	assert.Empty(t, kindsOf(run.sent))
	adaptive := []string{"1-step", "off"}
	i := 0
	require.Eventually(t, func() bool { // until the run is live
		i++
		s.AdaptiveEffort = adaptive[i%2]
		applied, err := sess.SetSettings(s)
		require.NoError(t, err)

		return applied == session.AppliedLive
	}, 5*time.Second, 5*time.Millisecond)
	assert.Equal(t, session.EffortPersistent, run.effort, "the run takes the effort now")
	assert.Equal(t, []persistent.Kind{persistent.KindMode, persistent.KindBudget}, kindsOf(run.sent), "with its messages")
	h.finishRun(run)

	next := h.runWith("more")
	assert.Equal(t, []persistent.Kind{persistent.KindBudget}, kindsOf(next.req.Messages))
	h.finishRun(next)
}

// TestPersistent_ModelChangedWhileStarting: a model chosen while the run
// was starting goes to the run with the next live change, so turning
// persistent on then sends the instructions for the model the run now
// sends.
func TestPersistent_ModelChangedWhileStarting(t *testing.T) {
	s := settings() // gpt-6-sol, no mode
	eng := newFakeEngine(fakeCaps{LiveInput: true, LiveEffort: true, LiveModel: true})
	eng.gate = make(chan struct{})
	sess, err := session.Open(context.Background(), eng, session.Options{Settings: s, Persistent: fakeModes{refresh: time.Hour}})
	require.NoError(t, err)
	t.Cleanup(func() { _ = sess.Close() })
	h := &harness{t: t, eng: eng, s: sess}
	_, err = sess.Submit("work")
	require.NoError(t, err)
	s.Model = "gpt-6.3-astra"
	_, err = sess.SetSettings(s)
	require.NoError(t, err)
	close(eng.gate)
	run := h.nextRun()

	// The model chosen while starting, sent again, is next-run while the run
	// starts and a live change once it is live: without the fix it never was.
	require.Eventually(t, func() bool {
		applied, err := sess.SetSettings(s)
		require.NoError(t, err)

		return applied == session.AppliedLive
	}, 5*time.Second, 5*time.Millisecond, "the run takes the model once live")
	s.Effort = session.EffortPersistent
	applied, err := sess.SetSettings(s)
	require.NoError(t, err)
	assert.Equal(t, session.AppliedLive, applied)
	assert.Equal(t, []persistent.Kind{persistent.KindMode, persistent.KindBudget}, kindsOf(run.sent))
	h.finishRun(run)
}

func TestSubagentEffort(t *testing.T) {
	modes := fakeModes{}
	assert.Equal(t, "low", session.SubagentEffort(session.EffortPersistent, "gpt-6.3-astra", modes), "the model's fallback")
	assert.Equal(t, "xhigh", session.SubagentEffort("xhigh", "gpt-6.3-astra", modes))
	assert.Equal(t, "high", session.SubagentEffort(session.EffortPersistent, "gpt-6.3-astra", nil))
}

// TestSettings_ChangesWhileStartingAllReachTheRun: every field changed
// while the run was starting goes to it when the change is sent again
// once it is live, so a live report means the run has them all.
func TestSettings_ChangesWhileStartingAllReachTheRun(t *testing.T) {
	s := settings()
	eng := newFakeEngine(fakeCaps{LiveModel: true, LiveMode: true})
	eng.gate = make(chan struct{})
	sess, err := session.Open(context.Background(), eng, session.Options{Settings: s})
	require.NoError(t, err)
	t.Cleanup(func() { _ = sess.Close() })
	h := &harness{t: t, eng: eng, s: sess}
	_, err = sess.Submit("work")
	require.NoError(t, err)
	s.Model = "gpt-6.3-astra"
	s = s.WithMode(approval.ModeReadOnly)
	_, err = sess.SetSettings(s)
	require.NoError(t, err)
	close(eng.gate)
	run := h.nextRun()

	require.Eventually(t, func() bool {
		applied, err := sess.SetSettings(s)
		require.NoError(t, err)

		return applied == session.AppliedLive
	}, 5*time.Second, 5*time.Millisecond)
	h.finishRun(run)
	assert.Equal(t, approval.ModeReadOnly, run.mode, "the mode reached the run with the model")
}
