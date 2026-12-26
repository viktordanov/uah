package session_test

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah-core/run/core"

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
	h := openModes(t, fakeCaps{LiveInput: true}, session.Options{Persistent: fakeModes{refresh: 100 * time.Millisecond}})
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
	time.Sleep(200 * time.Millisecond)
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
	<-run.opts.Started // a change before that waits for the run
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

// whileStarting submits work with the engine's Start held, runs during
// while the run starts, then lets it start and returns it once it is live:
// a steer sent while it started is delivered then.
func (h *harness) whileStarting(during func()) *fakeRun {
	h.t.Helper()
	h.eng.gate = make(chan struct{})
	_, err := h.s.Submit("work")
	require.NoError(h.t, err)
	during()
	steer, err := h.s.SteerNow("go on")
	require.NoError(h.t, err)
	close(h.eng.gate)
	run := h.nextRun()
	h.until(func(e core.Event) bool {
		d, ok := e.(session.InputDelivered)

		return ok && d.ID == steer.ID
	})

	return run
}

// set sends settings and returns when they apply and the event's waiting
// fields.
func (h *harness) set(s session.Settings) (session.Applied, []string) {
	h.t.Helper()
	applied, err := h.s.SetSettings(s)
	require.NoError(h.t, err)
	e := h.until(isType[session.SettingsChanged]).(session.SettingsChanged)
	require.Equal(h.t, s.Effort, e.Settings.Effort, "the event of this change")
	require.Equal(h.t, applied, e.Applied)

	return applied, e.Waiting
}

// TestPersistent_ChangeWhileStarting: effort persistent chosen while the run
// was starting waits for the next run, also when it is sent again once the
// run is live, so the run sends no message for it; the next run starts with
// them all.
func TestPersistent_ChangeWhileStarting(t *testing.T) {
	s := settings()
	s.Model, s.Effort = "gpt-6.3-astra", "high"
	h := openModes(t, fakeCaps{LiveInput: true, LiveEffort: true}, session.Options{Settings: s, Persistent: fakeModes{refresh: time.Hour}})
	s.Effort = session.EffortPersistent
	run := h.whileStarting(func() {
		applied, _ := h.set(s)
		assert.Equal(t, session.AppliedNextRun, applied, "the run is still starting")
	})
	applied, waiting := h.set(s)
	assert.Equal(t, session.AppliedNextRun, applied, "sent again, it still waits")
	assert.Equal(t, []string{"effort"}, waiting)
	assert.Empty(t, run.effort, "the run never took it")
	assert.Empty(t, kindsOf(run.sent))
	h.finishRun(run)

	next := h.runWith("more")
	assert.Equal(t, []persistent.Kind{persistent.KindMode, persistent.KindBudget}, kindsOf(next.req.Messages))
	h.finishRun(next)
}

// TestPersistent_ModelChangedWhileStarting: with a model chosen while the
// run was starting still waiting, effort persistent waits too, since the
// run's model has no such mode; the next run takes both with the messages.
func TestPersistent_ModelChangedWhileStarting(t *testing.T) {
	s := settings() // gpt-6-sol, no mode
	h := openModes(t, fakeCaps{LiveInput: true, LiveEffort: true, LiveModel: true}, session.Options{Settings: s, Persistent: fakeModes{refresh: time.Hour}})
	s.Model = "gpt-6.3-astra"
	run := h.whileStarting(func() { h.set(s) })
	s.Effort = session.EffortPersistent
	applied, waiting := h.set(s)
	assert.Equal(t, session.AppliedNextRun, applied)
	assert.Equal(t, []string{"model", "effort"}, waiting)
	assert.Empty(t, run.model, "the waiting model stays out of the run")
	assert.Empty(t, run.effort, "and the effort chosen for it")
	assert.Empty(t, kindsOf(run.sent))
	h.finishRun(run)

	next := h.runWith("more")
	assert.Equal(t, "gpt-6.3-astra", next.req.Model)
	assert.Equal(t, []persistent.Kind{persistent.KindMode, persistent.KindBudget}, kindsOf(next.req.Messages))
	h.finishRun(next)
}

func TestSubagentEffort(t *testing.T) {
	modes := fakeModes{}
	assert.Equal(t, "low", session.SubagentEffort(session.EffortPersistent, "gpt-6.3-astra", modes), "the model's fallback")
	assert.Equal(t, "xhigh", session.SubagentEffort("xhigh", "gpt-6.3-astra", modes))
	assert.Equal(t, "high", session.SubagentEffort(session.EffortPersistent, "gpt-6.3-astra", nil))
}

// TestPersistent_ModelWithoutTheEffortWaits: a run left at persistent,
// its new effort waiting, does not take a model without the mode: both
// wait, and the run keeps its messages.
func TestPersistent_ModelWithoutTheEffortWaits(t *testing.T) {
	s := settings()
	s.Model, s.Effort = "gpt-6.3-astra", session.EffortPersistent
	h := openModes(t, fakeCaps{LiveInput: true, LiveEffort: true, LiveModel: true}, session.Options{Settings: s})
	s.Effort = "high"
	run := h.whileStarting(func() { h.set(s) })
	s.Model = "gpt-6-sol"
	applied, waiting := h.set(s)
	assert.Equal(t, session.AppliedNextRun, applied)
	assert.Equal(t, []string{"model", "effort"}, waiting)
	assert.Empty(t, run.model)
	assert.Empty(t, run.effort)
	assert.Empty(t, kindsOf(run.sent), "the run is still at persistent, with its messages")
	h.finishRun(run)
}

// TestSettings_DeferredModeStaysDeferred: a mode chosen while the run was
// starting waits for the next run; a later effort change applies live
// without it, and says the mode still waits.
func TestSettings_DeferredModeStaysDeferred(t *testing.T) {
	s := settings().WithMode(approval.ModeReadOnly)
	h := openModes(t, fakeCaps{LiveInput: true, LiveEffort: true, LiveMode: true}, session.Options{Settings: s})
	s = s.WithMode(approval.ModeWorkspace)
	run := h.whileStarting(func() {
		applied, _ := h.set(s)
		assert.Equal(t, session.AppliedNextRun, applied)
	})
	s.Effort = "low"
	applied, waiting := h.set(s)
	assert.Equal(t, session.AppliedLive, applied, "the effort, all this change changed, went live")
	assert.Equal(t, []string{"mode"}, waiting, "the mode still waits")
	assert.Equal(t, "low", run.effort)
	assert.Empty(t, run.mode, "no write access mid-run")
	assert.Equal(t, approval.ModeReadOnly, run.opts.Mode)
	h.finishRun(run)

	next := h.runWith("more")
	assert.Equal(t, approval.ModeWorkspace, next.opts.Mode, "the next run has it")
	h.finishRun(next)
}

// TestSettings_WorkspaceAndModeWait: a workspace and mode chosen while the
// run was starting wait, sent again or with another mode: the run keeps its
// workspace, so no mode goes to it.
func TestSettings_WorkspaceAndModeWait(t *testing.T) {
	s := settings()
	h := openModes(t, fakeCaps{LiveInput: true, LiveMode: true}, session.Options{Settings: s})
	s.Workspace = "/other"
	s = s.WithMode(approval.ModeReadOnly)
	run := h.whileStarting(func() { h.set(s) })
	applied, waiting := h.set(s)
	assert.Equal(t, session.AppliedNextRun, applied, "sent again")
	assert.Equal(t, []string{"mode", "workspace"}, waiting)
	s = s.WithMode(approval.ModeAuto)
	applied, _ = h.set(s)
	assert.Equal(t, session.AppliedNextRun, applied, "another mode, for the other workspace")
	assert.Empty(t, run.mode)
	h.finishRun(run)
}

// TestSettings_MixedChange: of a change the run takes in part, the event
// names what waits, and the part it took is live.
func TestSettings_MixedChange(t *testing.T) {
	h := openModes(t, fakeCaps{LiveInput: true, LiveMode: true}, session.Options{Settings: settings()})
	s := settings()
	run := h.whileStarting(func() {})
	s.Model = "gpt-6.3-astra"
	s = s.WithMode(approval.ModeReadOnly)
	applied, waiting := h.set(s)
	assert.Equal(t, session.AppliedNextRun, applied)
	assert.Equal(t, []string{"model"}, waiting, "the run took the mode, not the model")
	assert.Equal(t, approval.ModeReadOnly, run.mode)
	h.finishRun(run)
}
