package state_test

import (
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
// answers: two folds around the message.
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

func TestRunFoldsAroundTheUsersMessages(t *testing.T) {
	s := liveRun(steeredRun(true))
	first := s.RunFold(&s.Items[s.Order("call:1")])
	require.NotNil(t, first)
	assert.True(t, first.Lead, "the first fold says how long the run worked")
	assert.Equal(t, 41*time.Minute, first.Wall)
	assert.Equal(t, 2, first.Calls.Count)
	assert.Equal(t, 1, first.Calls.Failed)
	assert.Equal(t, 1, first.Messages)
	second := s.RunFold(&s.Items[s.Order("call:3")])
	require.NotNil(t, second)
	assert.NotSame(t, first, second, "the user's message ends a fold")
	assert.False(t, second.Lead)
	for _, key := range []string{"msg:m1", "msg:m2"} {
		it := item(t, s, key)
		assert.Nil(t, s.RunFold(&it), key)
		assert.True(t, s.TranscriptVisible(&it), key)
	}
	for i := range s.Items {
		it := &s.Items[i]
		if it.Kind == state.KindAssistant && it.Key != first.First {
			assert.Equal(t, it.Final, s.TranscriptVisible(it), "only the final answer shows: %q", it.Text)
		}
	}
	assert.Equal(t, first.First, s.Items[s.Order(first.First)].Key)
	assert.Equal(t, state.KindTurn, s.Items[s.Order(first.First)].Kind, "the header is the fold's first item, though the view hides a turn")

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

func TestRunFoldTogglesAndCountsALateShellEnd(t *testing.T) {
	evs := append(steeredRun(true)[:3], // the update heads the fold
		called("9", "Bash", `{"command":"npm run dev","background":true}`), core.ToolStarted{CallID: "9", At: t0},
		core.ToolFinished{At: t0, CallID: "9", Name: "Bash", OK: true},
		engine.ShellUpdated{At: t0, ID: "shell-1", CallID: "9", Command: "npm run dev", State: engine.ShellRunning, Started: t0},
		core.AssistantMessage{At: t0, Text: "Started it.", Final: true})
	s := liveRun(evs)
	f := s.RunFold(&s.Items[s.Order("call:9")])
	require.NotNil(t, f)
	assert.Equal(t, 0, f.Calls.Failed)
	s = fold(s, engine.ShellUpdated{At: t0, ID: "shell-1", CallID: "9", Command: "npm run dev", State: engine.ShellExited, ExitCode: 2, Started: t0, Ended: t0.Add(time.Hour)})
	assert.Equal(t, 1, f.Calls.Failed, "a shell that fails after its run counts in the fold")

	call := item(t, s, "call:9")
	assert.False(t, s.TranscriptVisible(&call))
	s = fold(s, state.ToggleToolGroup{Key: f.First, Run: true})
	assert.True(t, f.Expanded)
	call = item(t, s, "call:9")
	assert.True(t, s.TranscriptVisible(&call))
}

// A run saved before it ended stays open, even after its page is
// regrouped; a finished run's leading reasoning folds with it.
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

func loadedRun(id string, evs ...core.Event) session.LoadedRun {
	return session.LoadedRun{Record: uaharness.RunRecord{Complete: true, Result: runResult(id)}, Events: evs}
}

// A shell started in one run and reported in a later one ends its call
// whichever page is read first.
func TestRunFoldShellEndAcrossPages(t *testing.T) {
	exit := 2
	note, err := engine.ShellNotification(engine.ShellEnd{ID: "shell-1", Command: "npm run dev", State: engine.ShellExited, ExitCode: &exit, Ran: "1m0s"})
	require.NoError(t, err)
	a := loadedRun("a", core.UserMessage{At: t0, ID: "m1", Text: "start it"},
		called("bg", "Bash", `{"command":"npm run dev","background":true}`), core.ToolStarted{CallID: "bg", At: t0},
		core.ToolFinished{At: t0, CallID: "bg", Name: "Bash", OK: true},
		core.AssistantMessage{At: t0, Text: "Started.", Final: true})
	b := loadedRun("b", core.UserMessage{At: t0, ID: "m2", Text: "and now?"},
		core.DeveloperMessage{At: t0, ID: "n1", Text: note},
		core.AssistantMessage{At: t0, Text: "It failed.", Final: true})
	check := func(s state.State) {
		t.Helper()
		call := item(t, s, "call:bg")
		assert.Equal(t, "exited 2", call.Ended)
		assert.True(t, call.Told)
		f := s.RunFold(&s.Items[s.Order("call:bg")])
		require.NotNil(t, f)
		assert.Equal(t, 1, f.Calls.Failed)
		n := item(t, s, "msg:n1")
		assert.False(t, n.Routine, "the call says it now")
	}
	together, _ := apply(opened(), state.HistoryLoaded{SessionID: "s", Runs: []session.LoadedRun{a, b}})
	check(together)
	paged, _ := apply(opened(), state.HistoryLoaded{SessionID: "s", Runs: []session.LoadedRun{b}, OlderRuns: 1})
	paged, _ = apply(paged, state.HistoryPrepended{Runs: []session.LoadedRun{a}})
	check(paged)
}

// A call ID used again for a question leaves the earlier run's fold, and
// a failed background launch never takes a shell's end.
func TestRunFoldReusedCallsAndFailedLaunches(t *testing.T) {
	s := liveRun(steeredRun(true))
	s = fold(s, core.RunStarted{At: t0, RunID: "r2", SessionID: "s"},
		called("3", engine.QuestionToolName, `{"questions":[]}`))
	q := item(t, s, "call:3")
	assert.Nil(t, s.RunFold(&q), "a question stays in view")
	assert.True(t, s.TranscriptVisible(&q))
	f := s.RunFold(&s.Items[s.Order("call:1")])
	require.NotNil(t, f)
	assert.Equal(t, 2, f.Calls.Count, "the fold no longer counts it")

	exit := 2
	note, err := engine.ShellNotification(engine.ShellEnd{ID: "shell-1", Command: "foo", State: engine.ShellExited, ExitCode: &exit})
	require.NoError(t, err)
	bg := `{"command":"foo","background":true}`
	s = fold(inWorkspace(), called("1", "Bash", bg), core.ToolFinished{At: t0, CallID: "1", Name: "Bash", OK: true},
		called("2", "Bash", bg), core.ToolFinished{At: t0, CallID: "2", Name: "Bash", OK: false, Detail: "exit 127"},
		core.DeveloperMessage{At: t0, ID: "n1", Text: note})
	assert.Equal(t, "exited 2", item(t, s, "call:1").Ended)
	assert.Equal(t, "exit 127", item(t, s, "call:2").Detail, "the failed launch keeps its own failure")
}

// A shell that ends before its launch reports still lets the call finish.
func TestRunFoldShellEndsBeforeItsLaunch(t *testing.T) {
	s := fold(inWorkspace(), called("1", "Bash", `{"command":"true","background":true}`), core.ToolStarted{CallID: "1", At: t0},
		engine.ShellUpdated{At: t0, ID: "shell-1", CallID: "1", Command: "true", State: engine.ShellRunning, Started: t0},
		engine.ShellUpdated{At: t0, ID: "shell-1", CallID: "1", Command: "true", State: engine.ShellExited, Started: t0, Ended: t0.Add(time.Second)},
		core.ToolFinished{At: t0, CallID: "1", Name: "Bash", OK: true})
	it := item(t, s, "call:1")
	assert.Equal(t, state.ToolOK, it.Tool)
	assert.Equal(t, "exited 0", it.Ended)
	assert.Equal(t, time.Second, it.Duration)
}

// Shell notifications read in with a middle page find their launch on an
// older one.
func TestRunFoldShellEndThreePages(t *testing.T) {
	exit := 3
	note, err := engine.ShellNotification(engine.ShellEnd{ID: "shell-1", Command: "npm run dev", State: engine.ShellExited, ExitCode: &exit})
	require.NoError(t, err)
	a := loadedRun("a", core.UserMessage{At: t0, ID: "m1", Text: "start it"},
		called("bg", "Bash", `{"command":"npm run dev","background":true}`), core.ToolStarted{CallID: "bg", At: t0},
		core.ToolFinished{At: t0, CallID: "bg", Name: "Bash", OK: true},
		core.AssistantMessage{At: t0, Text: "Started.", Final: true})
	b := loadedRun("b", core.UserMessage{At: t0, ID: "m2", Text: "and now?"}, core.DeveloperMessage{At: t0, ID: "n1", Text: note},
		core.AssistantMessage{At: t0, Text: "It failed.", Final: true})
	c := loadedRun("c", core.UserMessage{At: t0, ID: "m3", Text: "ok"}, core.AssistantMessage{At: t0, Text: "Done.", Final: true})
	s, _ := apply(opened(), state.HistoryLoaded{SessionID: "s", Runs: []session.LoadedRun{c}, OlderRuns: 2})
	s, _ = apply(s, state.HistoryPrepended{Runs: []session.LoadedRun{b}, Remaining: 1})
	s, _ = apply(s, state.HistoryPrepended{Runs: []session.LoadedRun{a}})
	assert.Equal(t, "exited 3", item(t, s, "call:bg").Ended)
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
}
