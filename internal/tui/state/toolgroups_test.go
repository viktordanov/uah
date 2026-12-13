package state_test

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uagent/core"

	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/internal/tui/state"
)

func startCommands(n int) state.State {
	s := inWorkspace()
	for i := 1; i <= n; i++ {
		id := fmt.Sprint(i)
		s = fold(s, called(id, "Bash", "git show "+id), core.ToolStarted{CallID: id, At: t0})
	}
	return s
}

func finishCommand(i int) core.ToolFinished {
	return core.ToolFinished{At: t0, CallID: fmt.Sprint(i), Name: "Bash", OK: true, Detail: "exit 0"}
}

func groupFor(t *testing.T, s *state.State, id int) *state.ToolGroup {
	t.Helper()
	i := s.Order(fmt.Sprintf("call:%d", id))
	require.GreaterOrEqual(t, i, 0)
	return s.ToolGroup(&s.Items[i])
}

func TestToolGroupsParallelCompletions(t *testing.T) {
	for _, order := range [][]int{{1, 2, 3, 4, 5}, {5, 4, 3, 2, 1}, {5, 4, 1, 2, 3}, {4, 3, 2, 5, 1}} {
		s := startCommands(5)
		for step, i := range order {
			g := groupFor(t, &s, i)
			require.NotNil(t, g)
			assert.Equal(t, len(order)-step, g.Active())
			require.NotNil(t, s.ActiveCommand(g))
			assert.Equal(t, state.ToolRunning, s.ActiveCommand(g).Tool)
			s = fold(s, finishCommand(i))
		}
		g := groupFor(t, &s, 1)
		require.NotNil(t, g)
		assert.Equal(t, "call:1", g.First)
		assert.Equal(t, "call:5", g.Last)
		assert.Zero(t, g.Active())
		assert.Nil(t, s.ActiveCommand(g))
		assert.Equal(t, 5, g.Count)
		for i := 1; i <= 5; i++ {
			assert.Same(t, g, groupFor(t, &s, i))
			it := item(t, s, fmt.Sprintf("call:%d", i))
			assert.Equal(t, i == 1, s.TranscriptVisible(&it))
			assert.Equal(t, 2, it.ActivityVersion(), "presentation changes do not count as new output")
		}
		s = fold(s, state.ToggleToolGroup{Key: g.First}, state.ToggleDetails{})
		assert.Nil(t, groupFor(t, &s, 3))
		s = fold(s, state.ToggleDetails{})
		assert.True(t, groupFor(t, &s, 3).Expanded)
		s = fold(s, state.ToggleToolGroup{Key: "call:3"})
		assert.True(t, groupFor(t, &s, 3).Expanded, "a click away from the head is ignored")
	}
}

func TestToolGroupWaitingAndInterrupted(t *testing.T) {
	s := fold(inWorkspace(), core.RunStarted{RunID: "r"}, called("1", "Bash", "date"), called("2", "Bash", "pwd"))
	g := groupFor(t, &s, 1)
	require.NotNil(t, g)
	assert.Equal(t, "call:1", s.ActiveCommand(g).Key)
	s = fold(s, core.ToolStarted{CallID: "2"})
	assert.Equal(t, "call:2", s.ActiveCommand(g).Key)
	s = fold(s, finishCommand(2), finishCommand(1), called("3", "Bash", "git status"), called("4", "Bash", "git diff"),
		core.ToolStarted{CallID: "3"}, core.RunFinished{Result: core.Result{Request: core.Request{RunID: "r"}, Status: core.StatusInterrupted}})
	require.Equal(t, 2, groupFor(t, &s, 1).Count)
	assert.Zero(t, groupFor(t, &s, 2).Active())
	for i := 3; i <= 4; i++ {
		assert.Nil(t, groupFor(t, &s, i))
		assert.Equal(t, state.ToolStopped, item(t, s, fmt.Sprintf("call:%d", i)).Tool)
	}
}

func TestToolGroupFailureWhileOpen(t *testing.T) {
	s := fold(startCommands(5), state.ToggleToolGroup{Key: "call:1"}, finishCommand(2), core.ToolFinished{CallID: "3", Detail: "exit 2"})
	assert.Nil(t, groupFor(t, &s, 3))
	left, right := groupFor(t, &s, 1), groupFor(t, &s, 5)
	require.NotNil(t, left)
	require.NotNil(t, right)
	assert.True(t, left.Expanded && right.Expanded)
	assert.Equal(t, 1, left.Active())
	assert.Equal(t, 2, right.Active())
	s = fold(s, state.ToggleToolGroup{Key: "call:4"})
	assert.Equal(t, "call:4", s.ActiveCommand(right).Key)
	assert.True(t, left.Expanded)
}

func TestToolGroupsLateNotesAndFailures(t *testing.T) {
	s := fold(startCommands(5), finishCommand(1), finishCommand(2), finishCommand(3), finishCommand(4), finishCommand(5))
	s = fold(s, engine.AutoReviewed{At: t0, Command: "git show 3", Outcome: "allow", Risk: "low", Reason: "owner approved"})
	require.Nil(t, groupFor(t, &s, 3))
	assert.Contains(t, item(t, s, "call:3").Note, "owner approved")
	require.Equal(t, 2, groupFor(t, &s, 1).Count)
	require.Equal(t, 2, groupFor(t, &s, 4).Count)
	s = fold(s, core.ToolFinished{CallID: "4", Detail: "exit 2"}, engine.ToolOutput{CallID: "4", Output: "bad path"})
	assert.Nil(t, groupFor(t, &s, 4))
	assert.Nil(t, groupFor(t, &s, 5))
	assert.Equal(t, "bad path", item(t, s, "call:4").ErrorLine)
	assert.Equal(t, 2, groupFor(t, &s, 1).Count)
}

func TestToolGroupsRespectVisibleBoundaries(t *testing.T) {
	for _, middle := range []any{
		core.UserMessage{ID: "ask", Text: "please pause"},
		core.AssistantMessage{Text: "Next I'll inspect the diff."},
		session.Notice{Level: session.LevelWarning, Message: "important"},
		called("3", "mcp__test__search", "{}"),
		called("3", "Bash", "{\"command\":\"make\",\"background\":true}"),
		core.RunStarted{RunID: "next"},
	} {
		s := fold(startCommands(1), finishCommand(1), middle)
		if _, ok := middle.(core.ToolCalled); ok {
			s = fold(s, finishCommand(3))
		}
		s = fold(s, called("2", "Bash", "pwd"), finishCommand(2))
		assert.Nil(t, groupFor(t, &s, 1), "%T", middle)
		assert.Nil(t, groupFor(t, &s, 2), "%T", middle)
	}
	s := fold(startCommands(1), finishCommand(1), core.TurnStarted{Turn: 2}, core.ReasoningSummary{Text: "check the diff"},
		called("2", "Bash", "pwd"), finishCommand(2))
	require.NotNil(t, groupFor(t, &s, 1))
	s.ShowReasoning = true
	assert.Nil(t, groupFor(t, &s, 1), "never bury a command across a visible reasoning line")
}

func TestToolGroupPrefixKeepsNewerDuplicate(t *testing.T) {
	all := savedRuns(2)
	all.Runs[0].Events = []core.Event{
		called("1", "Bash", "ls"), finishCommand(1),
		called("2", "Bash", "date"), finishCommand(2),
		called("3", "Bash", "pwd"), finishCommand(3),
	}
	all.Runs[1].Events = []core.Event{called("1", "Bash", "ls"), core.ToolFinished{CallID: "1", Detail: "exit 1"}}
	s := fold(opened(), state.HistoryLoaded{SessionID: all.SessionID, Runs: all.Runs[1:], OlderRuns: 1}, state.HistoryPrepended{Runs: all.Runs[:1]})
	assert.Nil(t, groupFor(t, &s, 1))
	require.NotNil(t, groupFor(t, &s, 2))
	assert.Equal(t, 2, groupFor(t, &s, 2).Count)
	assert.Equal(t, "call:2", groupFor(t, &s, 3).First)
}
