package state_test

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/run/core"
	uaharness "github.com/viktordanov/uah-core/run/harness"

	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/internal/tui/state"
)

// steeredRun works, takes a message from the user, works again and
// answers: one fold, with the message in view inside it.
func steeredRun(final bool) []core.Event {
	evs := []core.Event{
		core.UserMessage{At: t0, ID: "m1", Text: "fix the build"},
		core.TurnStarted{At: t0, Turn: 1},
		core.AssistantMessage{At: t0, Text: "Looking at the build."},
		called("1", "Bash", `{"command":"go build ./..."}`), finishCommand(1),
		called("2", "Bash", `{"command":"go test ./..."}`),
		core.ToolFinished{At: t0, CallID: "2", Name: "Bash", OK: false, Detail: "exit 1"},
		core.UserMessage{At: t0, ID: "m2", Text: "skip the vendored tests"},
		core.TurnStarted{At: t0, Turn: 2},
		called("3", "Bash", `{"command":"go vet ./..."}`), finishCommand(3),
	}
	if final {
		evs = append(evs, core.AssistantMessage{At: t0, Text: "Fixed.", Final: true})
	}

	return evs
}

func runResult(id string) core.Result {
	return core.Result{Request: core.Request{RunID: id, SessionID: "s"}, Status: core.StatusOK, StartedAt: t0, Wall: 41 * time.Minute}
}

func liveRun(evs []core.Event) state.State {
	s := fold(inWorkspace(), core.RunStarted{At: t0, RunID: "r1", SessionID: "s"})
	for _, e := range evs {
		s = fold(s, e)
	}

	return fold(s, core.RunFinished{At: t0.Add(41 * time.Minute), Result: runResult("r1")})
}

type foldView struct {
	Key, First   string
	Visible, Run bool
}

func foldsOf(s state.State) []foldView {
	var out []foldView
	for i := range s.Items {
		it := &s.Items[i]
		v := foldView{Key: it.Key, Visible: s.TranscriptVisible(it)}
		if f := s.RunFold(it); f != nil {
			v.First, v.Run = f.First, true
		}
		out = append(out, v)
	}

	return out
}

func TestRunFoldAroundTheUsersMessages(t *testing.T) {
	s := liveRun(steeredRun(true))
	f := s.RunFold(&s.Items[s.Order("call:1")])
	require.NotNil(t, f)
	assert.Same(t, f, s.RunFold(&s.Items[s.Order("call:3")]), "a steering message does not end the fold")
	assert.Equal(t, 41*time.Minute, f.Wall)
	assert.Equal(t, 3, f.Calls.Count)
	assert.Equal(t, 1, f.Calls.Failed)
	assert.Equal(t, 1, f.Messages)
	for _, key := range []string{"msg:m1", "msg:m2"} {
		it := item(t, s, key)
		assert.Nil(t, s.RunFold(&it), key)
		assert.True(t, s.TranscriptVisible(&it), key)
	}
	for i := range s.Items {
		it := &s.Items[i]
		if it.Kind == state.KindAssistant && it.Key != f.First {
			assert.Equal(t, it.Final, s.TranscriptVisible(it), "only the final answer shows: %q", it.Text)
			assert.Equal(t, it.Final, s.RunFold(it) == nil, "the final answer is not in the fold")
		}
	}
	assert.Equal(t, state.KindTurn, s.Items[s.Order(f.First)].Kind, "the header is the fold's first item, though the view hides a turn")
	assert.Greater(t, s.Order(f.First), s.Order("msg:m1"), "the fold starts after the user's message")

	s.Details = true
	assert.Nil(t, s.RunFold(&s.Items[s.Order("call:1")]), "the details view shows every row")
	s.Details, s.NoRunFolds = false, true
	assert.Nil(t, s.RunFold(&s.Items[s.Order("call:1")]), "and so does fold_runs = false")
}

func TestRunFoldNeedsAFinalAnswer(t *testing.T) {
	s := liveRun(steeredRun(false))
	for i := range s.Items {
		assert.Nil(t, s.RunFold(&s.Items[i]), s.Items[i].Key)
	}
}

func TestRunFoldReplaysAsItFolded(t *testing.T) {
	live := liveRun(steeredRun(true))
	loaded, _ := apply(opened(), state.HistoryLoaded{SessionID: "s", Runs: []session.LoadedRun{{
		Record: uaharness.RunRecord{Complete: true, Result: runResult("r1")},
		Events: steeredRun(true),
	}}})
	var liveFolds, loadedFolds []foldView
	for _, v := range foldsOf(live) {
		if v.Run || v.Key == "msg:m1" || v.Key == "msg:m2" {
			liveFolds = append(liveFolds, v)
		}
	}
	for _, v := range foldsOf(loaded) {
		if v.Run || v.Key == "msg:m1" || v.Key == "msg:m2" {
			loadedFolds = append(loadedFolds, v)
		}
	}
	assert.Equal(t, liveFolds, loadedFolds)
}

// A question stays in view inside the fold, and a shell's end after the
// run stays in view after it.
func TestRunFoldKeepsQuestionsAndLateRowsInView(t *testing.T) {
	run := steeredRun(true)
	evs := append(append(append([]core.Event{}, run[:5]...),
		called("q", engine.QuestionToolName, `{"questions":[]}`),
		called("9", "Bash", `{"command":"npm run dev","background":true}`), core.ToolStarted{CallID: "9", At: t0},
		core.ToolFinished{At: t0, CallID: "9", Name: "Bash", OK: true},
		engine.ShellUpdated{At: t0, ID: "shell-1", CallID: "9", Command: "npm run dev", State: engine.ShellRunning, Started: t0}),
		run[5:]...)
	s := liveRun(evs)
	f := s.RunFold(&s.Items[s.Order("call:9")])
	require.NotNil(t, f)
	assert.Same(t, f, s.RunFold(&s.Items[s.Order("call:1")]), "the question does not end the fold")
	q := item(t, s, "call:q")
	assert.Nil(t, s.RunFold(&q))
	assert.True(t, s.TranscriptVisible(&q))

	s = fold(s, engine.ShellUpdated{At: t0, ID: "shell-1", CallID: "9", Command: "npm run dev", State: engine.ShellExited, ExitCode: 2, Started: t0, Ended: t0.Add(time.Hour)})
	last := s.Items[len(s.Items)-1]
	assert.True(t, strings.HasPrefix(last.Text, "background shell shell-1 exited 2"), last.Text)
	assert.Nil(t, s.RunFold(&last))
	assert.True(t, s.TranscriptVisible(&last), "after the run, it stands on its own")
	assert.Equal(t, 1, f.Calls.Failed, "and the fold's counts stay")

	call := item(t, s, "call:9")
	assert.False(t, s.TranscriptVisible(&call))
	s = fold(s, state.ToggleToolGroup{Key: f.First, Run: true})
	assert.True(t, f.Expanded)
	call = item(t, s, "call:9")
	assert.True(t, s.TranscriptVisible(&call))
}

// A run saved before it ended stays open; a finished run's leading
// reasoning folds with it.
func TestRunFoldEligibility(t *testing.T) {
	run := steeredRun(true)
	evs := append([]core.Event{run[0], core.ReasoningSummary{At: t0, Text: "Plan the build fix."}}, run[1:]...)
	loaded, _ := apply(opened(), state.HistoryLoaded{SessionID: "s", Runs: []session.LoadedRun{{
		Record: uaharness.RunRecord{Complete: false, Result: runResult("r1")},
		Events: evs,
	}}})
	for i := range loaded.Items {
		assert.Nil(t, loaded.RunFold(&loaded.Items[i]), loaded.Items[i].Key)
	}

	s := liveRun(evs)
	s, _ = apply(s, state.Submit{Text: "/reasoning"})
	for i := range s.Items {
		if it := &s.Items[i]; it.Kind == state.KindReasoning {
			assert.NotNil(t, s.RunFold(it), "leading reasoning folds")
			assert.True(t, s.TranscriptVisible(it), "as its header")
		}
	}
}

// A run with a selection or a search match in it folds only once both
// are gone; neither moves.
func TestRunFoldWaitsForASelectionOrSearch(t *testing.T) {
	s := fold(inWorkspace(), core.RunStarted{At: t0, RunID: "r1", SessionID: "s"})
	for _, e := range steeredRun(true) {
		s = fold(s, e)
	}
	s.Selection = &state.Selection{Anchor: state.TextPos{Key: "call:1", Line: 1}, Head: state.TextPos{Key: "call:1", Line: 1}}
	s = fold(s, core.RunFinished{At: t0, Result: runResult("r1")})
	assert.Nil(t, s.RunFold(&s.Items[s.Order("call:1")]), "the selection is in the run")
	assert.Equal(t, state.TextPos{Key: "call:1", Line: 1}, s.Selection.Anchor)
	s.Selection = nil
	s = fold(s, state.DraftChanged{})
	assert.NotNil(t, s.RunFold(&s.Items[s.Order("call:1")]), "it folds once the selection is gone")

	s = fold(inWorkspace(), core.RunStarted{At: t0, RunID: "r1", SessionID: "s"})
	for _, e := range steeredRun(true) {
		s = fold(s, e)
	}
	s.Find = &state.TranscriptSearch{Query: "vet", Keys: []string{"call:3"}}
	s = fold(s, core.RunFinished{At: t0, Result: runResult("r1")})
	assert.Nil(t, s.RunFold(&s.Items[s.Order("call:1")]), "a match is in the run")
	s.Find = nil
	s = fold(s, state.DraftChanged{})
	assert.NotNil(t, s.RunFold(&s.Items[s.Order("call:1")]))
}

// Live, the user's message is put when it is sent, before the run starts,
// and a message sent during the run is put where it arrives: the run folds
// as its replay does.
func TestRunFoldLiveOrder(t *testing.T) {
	send := func(id, text string) []any {
		return []any{session.InputQueued{At: t0, Input: core.UserInput{ID: id, Text: text}}, session.InputSent{At: t0, IDs: []string{id}}}
	}
	run := steeredRun(true)
	s := fold(inWorkspace(), send("m1", "fix the build")...)
	s = fold(s, core.RunStarted{At: t0, RunID: "r1", SessionID: "s"})
	for i, e := range run {
		if i == 6 {
			s = fold(s, send("m2", "skip the vendored tests")...)
		}
		s = fold(s, e)
	}
	s = fold(s, core.RunFinished{At: t0.Add(41 * time.Minute), Result: runResult("r1")})
	f := s.RunFold(&s.Items[s.Order("call:1")])
	require.NotNil(t, f, "the first call folds")
	assert.Same(t, f, s.RunFold(&s.Items[s.Order("call:3")]))
	assert.Equal(t, 3, f.Calls.Count)

	loaded, _ := apply(opened(), state.HistoryLoaded{SessionID: "s", Runs: []session.LoadedRun{{
		Record: uaharness.RunRecord{Complete: true, Result: runResult("r1")},
		Events: run,
	}}})
	keep := func(s state.State) []foldView {
		var out []foldView
		for _, v := range foldsOf(s) {
			if v.Run || v.Key == "msg:m1" || v.Key == "msg:m2" {
				out = append(out, v)
			}
		}
		return out
	}
	assert.Equal(t, keep(loaded), keep(s))
}

// A selection from the user's message to the final answer covers the
// run, though neither end is in its fold.
func TestRunFoldWaitsForASelectionAcrossIt(t *testing.T) {
	s := fold(inWorkspace(), core.RunStarted{At: t0, RunID: "r1", SessionID: "s"})
	for _, e := range steeredRun(true) {
		s = fold(s, e)
	}
	final := ""
	for i := range s.Items {
		if s.Items[i].Final {
			final = s.Items[i].Key
		}
	}
	s.Selection = &state.Selection{Anchor: state.TextPos{Key: "msg:m1", Line: 1}, Head: state.TextPos{Key: final, Line: 1}}
	s = fold(s, core.RunFinished{At: t0, Result: runResult("r1")})
	assert.Nil(t, s.RunFold(&s.Items[s.Order("call:1")]))
}

func loadedRun(id string, evs ...core.Event) session.LoadedRun {
	return session.LoadedRun{Record: uaharness.RunRecord{Complete: true, Result: runResult(id)}, Events: evs}
}

// A page whose duplicate call was dropped from inside a fold counts what
// is left; a call ID a later run uses again stays in view.
func TestRunFoldRecountsAndReusedLiveCalls(t *testing.T) {
	run := func(id string, calls ...string) session.LoadedRun {
		evs := []core.Event{core.UserMessage{At: t0, ID: "u-" + id, Text: id}}
		for _, c := range calls {
			ok := c != "b"
			evs = append(evs, called(c, "Bash", `{"command":"go test `+c+`"}`), core.ToolFinished{At: t0, CallID: c, Name: "Bash", OK: ok, Detail: "exit 1"})
		}
		return loadedRun(id, append(evs, core.AssistantMessage{At: t0, Text: "Done " + id, Final: true})...)
	}
	s, _ := apply(opened(), state.HistoryLoaded{SessionID: "s", Runs: []session.LoadedRun{run("new", "b")}, OlderRuns: 1})
	s, _ = apply(s, state.HistoryPrepended{Runs: []session.LoadedRun{run("old", "a", "b", "c")}})
	f := s.RunFold(&s.Items[s.Order("call:a")])
	require.NotNil(t, f)
	assert.Equal(t, 2, f.Calls.Count)
	assert.Equal(t, 0, f.Calls.Failed, "the failed duplicate is the newer run's")

	live := liveRun(steeredRun(true))
	live = fold(live, core.RunStarted{At: t0, RunID: "r2", SessionID: "s"}, called("1", "Bash", `{"command":"go build"}`))
	again := item(t, live, "call:1")
	assert.Nil(t, live.RunFold(&again))
	assert.True(t, live.TranscriptVisible(&again), "the new run's call shows")
	f = live.RunFold(&live.Items[live.Order("call:2")])
	require.NotNil(t, f)
	assert.Equal(t, 2, f.Calls.Count, "the earlier run's fold no longer counts it")
}

// A replay puts the user's message after the run's start and what uah
// sent the model with it: the header still goes after the message.
func TestRunFoldHeaderAfterTheUsersMessage(t *testing.T) {
	evs := append([]core.Event{core.DeveloperMessage{At: t0, ID: "d1", Text: "context for the model"}}, steeredRun(true)...)
	loaded, _ := apply(opened(), state.HistoryLoaded{SessionID: "s", Runs: []session.LoadedRun{loadedRun("r1", evs...)}})
	f := loaded.RunFold(&loaded.Items[loaded.Order("call:1")])
	require.NotNil(t, f)
	assert.Greater(t, loaded.Order(f.First), loaded.Order("msg:m1"))
	d := item(t, loaded, "msg:d1")
	assert.Same(t, f, loaded.RunFold(&d), "uah's note folds")
	assert.False(t, loaded.TranscriptVisible(&d))
	loaded = fold(loaded, state.ToggleToolGroup{Key: f.First, Run: true})
	d = item(t, loaded, "msg:d1")
	assert.True(t, loaded.TranscriptVisible(&d), "and shows when the fold opens")
}

// An answer the model went on from, as a goal's continuation does, is not
// the run's final answer.
func TestRunFoldNeedsTheLastAnswer(t *testing.T) {
	evs := append(steeredRun(true), core.TurnStarted{At: t0, Turn: 3}, called("4", "Bash", `{"command":"go test ./..."}`), finishCommand(4))
	s := liveRun(evs)
	for i := range s.Items {
		assert.Nil(t, s.RunFold(&s.Items[i]), s.Items[i].Key)
	}
}

// A rewind into a folded run opens what is left of it.
func TestRunFoldRewind(t *testing.T) {
	s := liveRun(steeredRun(true))
	require.NotNil(t, s.RunFold(&s.Items[s.Order("call:1")]))
	s = fold(s, engine.Rewound{MessageID: "m2"})
	for i := range s.Items {
		assert.Nil(t, s.RunFold(&s.Items[i]), s.Items[i].Key)
	}
	call := item(t, s, "call:1")
	assert.True(t, s.TranscriptVisible(&call) || s.ToolGroup(&call) != nil)
}

// A selection from the banner to the final answer covers the run.
func TestRunFoldWaitsForASelectionFromTheBanner(t *testing.T) {
	s := fold(inWorkspace(), core.RunStarted{At: t0, RunID: "r1", SessionID: "s"})
	for _, e := range steeredRun(true) {
		s = fold(s, e)
	}
	final := ""
	for i := range s.Items {
		if s.Items[i].Final {
			final = s.Items[i].Key
		}
	}
	s.Selection = &state.Selection{Anchor: state.TextPos{Key: state.BannerKey, Line: 1}, Head: state.TextPos{Key: final, Line: 1}}
	s = fold(s, core.RunFinished{At: t0, Result: runResult("r1")})
	assert.Nil(t, s.RunFold(&s.Items[s.Order("call:1")]))
}

// A selection inside the final answer keeps the run from folding too.
func TestRunFoldWaitsForASelectionInTheAnswer(t *testing.T) {
	s := fold(inWorkspace(), core.RunStarted{At: t0, RunID: "r1", SessionID: "s"})
	for _, e := range steeredRun(true) {
		s = fold(s, e)
	}
	final := ""
	for i := range s.Items {
		if s.Items[i].Final {
			final = s.Items[i].Key
		}
	}
	s.Selection = &state.Selection{Anchor: state.TextPos{Key: final, Line: 1}, Head: state.TextPos{Key: final, Line: 1}}
	s = fold(s, core.RunFinished{At: t0, Result: runResult("r1")})
	assert.Nil(t, s.RunFold(&s.Items[s.Order("call:1")]))
}

// A /clear during a run takes its start; what the run does after it folds.
func TestRunFoldAfterAClear(t *testing.T) {
	s := fold(opened(), core.RunStarted{At: t0, RunID: "r1", SessionID: "s"},
		core.UserMessage{At: t0, ID: "m1", Text: "go"},
		called("1", "Bash", `{"command":"go build"}`), finishCommand(1))
	s, _ = apply(s, state.Submit{Text: "/clear"})
	require.Negative(t, s.Order("run:r1"), "the clear took the run's start")
	s = fold(s, called("2", "Bash", `{"command":"go vet"}`), finishCommand(2),
		core.AssistantMessage{At: t0, Text: "Done.", Final: true},
		core.RunFinished{At: t0, Result: runResult("r1")})
	assert.NotNil(t, s.RunFold(&s.Items[s.Order("call:2")]))
}

// An answer the model went on from folds as a message.
func TestRunFoldTakesEarlierAnswers(t *testing.T) {
	evs := append(steeredRun(true), core.TurnStarted{At: t0, Turn: 3}, called("4", "Bash", `{"command":"go test ./..."}`), finishCommand(4),
		core.AssistantMessage{At: t0, Text: "All done.", Final: true})
	s := liveRun(evs)
	f := s.RunFold(&s.Items[s.Order("call:1")])
	require.NotNil(t, f)
	assert.Equal(t, 2, f.Messages)
	var shown []string
	for i := range s.Items {
		if it := &s.Items[i]; it.Kind == state.KindAssistant && s.TranscriptVisible(it) && it.Key != f.First {
			shown = append(shown, it.Text)
		}
	}
	assert.Equal(t, []string{"All done."}, shown)
}

// Live, a message sent before the first call but after the first turn
// steers: the header stays before it, as on replay.
func TestRunFoldEarlySteeringKeepsTheHeader(t *testing.T) {
	send := func(id, text string) []any {
		return []any{session.InputQueued{At: t0, Input: core.UserInput{ID: id, Text: text}}, session.InputSent{At: t0, IDs: []string{id}}}
	}
	run := []core.Event{
		core.UserMessage{At: t0, ID: "m1", Text: "fix it"},
		core.TurnStarted{At: t0, Turn: 1},
		core.UserMessage{At: t0, ID: "m2", Text: "and test it"},
		called("1", "Bash", `{"command":"go test ./..."}`), finishCommand(1),
		core.AssistantMessage{At: t0, Text: "Done.", Final: true},
	}
	s := fold(inWorkspace(), send("m1", "fix it")...)
	s = fold(s, core.RunStarted{At: t0, RunID: "r1", SessionID: "s"}, run[0], run[1])
	s = fold(s, send("m2", "and test it")...)
	for _, e := range run[2:] {
		s = fold(s, e)
	}
	s = fold(s, core.RunFinished{At: t0, Result: runResult("r1")})
	loaded, _ := apply(opened(), state.HistoryLoaded{SessionID: "s", Runs: []session.LoadedRun{loadedRun("r1", run...)}})
	live := s.RunFold(&s.Items[s.Order("call:1")])
	replayed := loaded.RunFold(&loaded.Items[loaded.Order("call:1")])
	require.NotNil(t, live)
	require.NotNil(t, replayed)
	assert.Less(t, s.Order(live.First), s.Order("msg:m2"), "live")
	assert.Less(t, loaded.Order(replayed.First), loaded.Order("msg:m2"), "replay")
}

// A call ID a later run uses again leaves the earlier run's fold at once,
// even while a selection holds that run.
func TestRunFoldReusedCallUnderASelection(t *testing.T) {
	s := liveRun(steeredRun(true))
	final := ""
	for i := range s.Items {
		if s.Items[i].Final {
			final = s.Items[i].Key
		}
	}
	s.Selection = &state.Selection{Anchor: state.TextPos{Key: final, Line: 1}, Head: state.TextPos{Key: final, Line: 1}}
	s = fold(s, core.RunStarted{At: t0, RunID: "r2", SessionID: "s"}, called("2", "Bash", `{"command":"go generate"}`))
	again := item(t, s, "call:2")
	assert.Nil(t, s.RunFold(&again))
	f := s.RunFold(&s.Items[s.Order("call:1")])
	require.NotNil(t, f)
	assert.Zero(t, f.Calls.Failed, "the old failure left with the call")
}

// A search that stays on a match in a run that waited on it leaves the
// match in view when the run folds.
func TestRunFoldStayOnAMatch(t *testing.T) {
	s := fold(inWorkspace(), core.RunStarted{At: t0, RunID: "r1", SessionID: "s"})
	for _, e := range steeredRun(true) {
		s = fold(s, e)
	}
	key := ""
	for i := range s.Items {
		if it := &s.Items[i]; it.Kind == state.KindAssistant && !it.Final {
			key = it.Key
		}
	}
	s.Find = &state.TranscriptSearch{Query: "Looking", Keys: []string{key}, Browsing: true}
	s = fold(s, core.RunFinished{At: t0, Result: runResult("r1")})
	require.Nil(t, s.RunFold(&s.Items[s.Order("call:1")]))
	s = fold(s, state.FindStay{At: state.TextPos{Key: key, Line: 1}, Width: 80})
	f := s.RunFold(&s.Items[s.Order("call:1")])
	require.NotNil(t, f, "the run folds")
	it := item(t, s, key)
	assert.True(t, s.TranscriptVisible(&it), "open around the match")
}

// TestRunFoldKeepsItsRowsWhenARowChanges: a row of a finished run that
// changes and stays in its fold, as a subagent's that still works, keeps
// the fold: no other row is drawn again, and the header only when its
// counts change.
func TestRunFoldKeepsItsRowsWhenARowChanges(t *testing.T) {
	evs := steeredRun(true)
	spawn := engine.AgentUpdated{At: t0, ID: "a1", Nickname: "Ada", State: engine.AgentRunning, Started: t0, CallID: "1", Task: "look"}
	s := liveRun(append(evs[:4:4], append([]core.Event{spawn}, evs[4:]...)...))
	i := s.Order("agent:a1")
	require.GreaterOrEqual(t, i, 0)
	f := s.RunFold(&s.Items[i])
	require.NotNil(t, f, "the subagent's row is in the run's fold")
	versions := func() map[string]int {
		v := map[string]int{}
		for _, it := range s.Items {
			v[it.Key] = it.Version
		}

		return v
	}
	before := versions()

	s = fold(s, engine.AgentActivity{At: t0, ID: "a1", Event: core.ToolCalled{At: t0, CallID: "x1", Name: "Bash", Label: "ls"}})

	assert.Same(t, f, s.RunFold(&s.Items[i]), "the same fold")
	after := versions()
	for key, v := range before {
		if key != "agent:a1" {
			assert.Equal(t, v, after[key], "%s is not drawn again", key)
		}
	}

	// A call that fails late changes the header's count, so the header
	// is drawn again, and still no other row.
	failed := f.Calls.Failed
	before = versions()
	s = fold(s, core.ToolFinished{At: t0, CallID: "3", Name: "Bash", OK: false, Detail: "exit 2"})

	assert.Same(t, f, s.RunFold(&s.Items[i]), "the same fold")
	assert.Equal(t, failed+1, f.Calls.Failed)
	after = versions()
	for key, v := range before {
		if key != f.First && key != "call:3" {
			assert.Equal(t, v, after[key], "%s is not drawn again", key)
		}
	}
	assert.Greater(t, after[f.First], before[f.First], "the header is drawn again")
}

// TestRunFoldHiddenDrawsNothingAgain: with folds off, a run that finishes
// still folds, for when they are turned on, but draws no row again for it.
func TestRunFoldHiddenDrawsNothingAgain(t *testing.T) {
	for _, off := range []bool{false, true} {
		s := fold(inWorkspace(), core.RunStarted{At: t0, RunID: "r1", SessionID: "s"})
		s.NoRunFolds = off
		for _, e := range steeredRun(true) {
			s = fold(s, e)
		}
		i := s.Order("call:1")
		require.GreaterOrEqual(t, i, 0)
		version := s.Items[i].Version

		s = fold(s, core.RunFinished{At: t0.Add(41 * time.Minute), Result: runResult("r1")})

		if off {
			assert.Equal(t, version, s.Items[i].Version, "no row is drawn again")
			assert.Nil(t, s.RunFold(&s.Items[i]))
			s.NoRunFolds = false
		} else {
			assert.Greater(t, s.Items[i].Version, version)
		}
		require.NotNil(t, s.RunFold(&s.Items[i]), "folded when folds show")
	}
}
