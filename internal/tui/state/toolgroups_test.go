package state_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/harness/tool"
	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/agents"
	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/mcp"
	"github.com/viktordanov/uah/internal/patch"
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
	g := groupFor(t, &s, 3)
	require.NotNil(t, g)
	assert.True(t, g.Expanded)
	assert.Equal(t, 3, g.Active())
	assert.Equal(t, 1, g.Failed)
	assert.Equal(t, []state.ToolCount{{Label: "command", Done: 2}}, g.Counts)
	s = fold(s, state.ToggleToolGroup{Key: "call:1"})
	assert.Equal(t, "call:1", s.ActiveCommand(g).Key)
	assert.Same(t, g, groupFor(t, &s, 5))
}

func TestToolGroupsLateNotesAndFailures(t *testing.T) {
	s := fold(startCommands(5), finishCommand(1), finishCommand(2), finishCommand(3), finishCommand(4), finishCommand(5))
	s = fold(s, engine.AutoReviewed{At: t0, Command: "git show 3", Outcome: "allow", Risk: "low", Reason: "owner approved"})
	g := groupFor(t, &s, 1)
	require.NotNil(t, g)
	assert.Contains(t, item(t, s, "call:3").Note, "owner approved")
	assert.Equal(t, 5, g.Count, "an approval stays in its call's group")
	for i := 2; i <= 5; i++ {
		assert.Same(t, g, groupFor(t, &s, i))
	}
	s = fold(s, core.ToolFinished{CallID: "4", Detail: "exit 2"}, engine.ToolOutput{CallID: "4", Output: "bad path"})
	assert.Same(t, g, groupFor(t, &s, 4))
	assert.Equal(t, 1, g.Failed, "the exit code and its stderr count once")
	assert.Equal(t, []state.ToolCount{{Label: "command", Done: 5}}, g.Counts)
	assert.Equal(t, "bad path", item(t, s, "call:4").ErrorLine)
	s = fold(s, engine.AutoReviewed{At: t0, Command: "git show 4", Outcome: "allow", Risk: "medium", Reason: "read-only"})
	assert.Same(t, g, groupFor(t, &s, 4))
	assert.Equal(t, 1, g.Failed)
	s = fold(s, finishCommand(4))
	assert.Zero(t, g.Failed)
}

func TestToolGroupsAdvisorCalls(t *testing.T) {
	run := func(s state.State) state.State {
		s = fold(s, called("1", "Bash", "git status"), finishCommand(1),
			called("2", engine.AdvisorToolName, "{}"), core.ToolFinished{At: t0, CallID: "2", Name: engine.AdvisorToolName, OK: true},
			engine.ToolOutput{CallID: "2", Result: "check the snapshot first"},
			called("3", "Bash", "git diff"), finishCommand(3))

		return s
	}
	s := run(inWorkspace())
	g := groupFor(t, &s, 1)
	require.NotNil(t, g)
	assert.Equal(t, 3, g.Count, "the advisor joins the commands around it")
	assert.Equal(t, []state.ToolCount{{Label: "command", Done: 2}, {Label: "advisor call", Done: 1}}, g.Counts)

	apart := inWorkspace()
	apart.NoAdvisorGroups = true
	s = run(apart)
	assert.Nil(t, groupFor(t, &s, 1))
	assert.Nil(t, groupFor(t, &s, 2), "the advisor keeps its own row")
	assert.Nil(t, groupFor(t, &s, 3))
}

func TestToolGroupsAgentActions(t *testing.T) {
	run := func(s state.State) state.State {
		s = fold(s, called("1", "Bash", "git status"), finishCommand(1))
		for i, name := range []string{"send_input", "send_input", "wait_agent"} {
			id := fmt.Sprint(i + 2)
			s = fold(s, called(id, name, `{"target":"subagent-1","message":"go on"}`), core.ToolFinished{At: t0, CallID: id, Name: name, OK: true})
		}

		return fold(s, called("5", "Bash", "git diff"), finishCommand(5))
	}
	s := run(inWorkspace())
	g := groupFor(t, &s, 1)
	require.NotNil(t, g)
	assert.Equal(t, 5, g.Count, "sends and waits join the commands around them")
	assert.Equal(t, []state.ToolCount{{Label: "command", Done: 2}, {Label: "agent action", Done: 3}}, g.Counts)

	apart := inWorkspace()
	apart.NoAgentGroups = true
	s = run(apart)
	assert.Nil(t, groupFor(t, &s, 2), "a send keeps its own row")
	assert.Nil(t, groupFor(t, &s, 5))
}

func TestToolGroupsRespectVisibleBoundaries(t *testing.T) {
	for _, middle := range []any{
		core.UserMessage{ID: "ask", Text: "please pause"},
		core.AssistantMessage{Text: "Next I'll inspect the diff."},
		session.Notice{Level: session.LevelWarning, Message: "important"},
		core.RunStarted{RunID: "next"},
	} {
		s := fold(startCommands(1), finishCommand(1), middle)
		s = fold(s, called("2", "Bash", "pwd"), finishCommand(2))
		assert.Nil(t, groupFor(t, &s, 1), "%T", middle)
		assert.Nil(t, groupFor(t, &s, 2), "%T", middle)
	}
	s := fold(startCommands(1), finishCommand(1), core.TurnStarted{Turn: 2}, core.ReasoningSummary{Text: "check the diff"},
		called("2", "Bash", "pwd"), finishCommand(2))
	require.NotNil(t, groupFor(t, &s, 1))
	s = fold(s, state.Submit{Text: "/reasoning"})
	assert.Nil(t, groupFor(t, &s, 1), "never bury a command across a visible reasoning line")
}

func TestToolGroupsAtReasoningUpdates(t *testing.T) {
	s := fold(startCommands(2), finishCommand(1), finishCommand(2),
		core.ReasoningSummary{Text: "Checking the diff."}, core.TurnStarted{Turn: 2},
		called("3", "mcp__ctx__grep", "{}"), finishCommand(3),
		called("4", "SkillUse", "testing"), finishCommand(4))
	require.Equal(t, 4, groupFor(t, &s, 1).Count)
	s = fold(s, state.Submit{Text: "/reasoning"})
	left, right := groupFor(t, &s, 1), groupFor(t, &s, 4)
	require.NotNil(t, left)
	require.NotNil(t, right)
	assert.Equal(t, 2, left.Count)
	assert.Equal(t, 2, right.Count)
	s = fold(s, state.ToggleToolGroup{Key: right.First}, state.Submit{Text: "/reasoning"})
	g := groupFor(t, &s, 1)
	require.NotNil(t, g)
	assert.True(t, g.Expanded)
	assert.Equal(t, []state.ToolCount{{Label: "command", Done: 2}, {Label: "MCP call", Done: 1}, {Label: "skill", Done: 1}}, g.Counts)
}

func TestToolGroupScriptedComputerUse(t *testing.T) {
	s := fold(startCommands(1), engine.ToolBridgeCalled{At: t0, Name: "computer_use", Arguments: `{"action":"list_apps"}`, OK: true}, finishCommand(1))
	g := groupFor(t, &s, 1)
	require.NotNil(t, g)
	assert.Equal(t, []state.ToolCount{{Label: "command", Done: 1}, {Label: "Computer Use call", Done: 1}}, g.Counts)
	last := item(t, s, g.Last)
	assert.Empty(t, last.Verb, "use the Computer Use label")
	assert.Equal(t, " · uah tool", last.Parts[len(last.Parts)-1].Text)
}

func TestToolGroupsAfterRetractedUpdate(t *testing.T) {
	s := fold(startCommands(2), engine.TextDelta{ItemID: "delta", Text: "Checking the results."},
		called("3", "mcp__ctx__grep", "{}"), called("4", "SkillUse", "testing"))
	assert.Equal(t, 2, groupFor(t, &s, 1).Count)
	assert.Equal(t, 2, groupFor(t, &s, 3).Count)
	s = fold(s, engine.StreamReset{})
	assert.Equal(t, 4, groupFor(t, &s, 1).Count)
	assert.Same(t, groupFor(t, &s, 1), groupFor(t, &s, 4))
}

func TestToolGroupsOnOlderPageWithVisibleReasoning(t *testing.T) {
	all := savedRuns(2)
	all.Runs[0].Events = []core.Event{
		called("1", "SkillUse", "testing"), finishCommand(1),
		called("2", "Bash", "ls"), finishCommand(2),
		core.ReasoningSummary{Text: "Checking the results."},
		called("3", "mcp__ctx__grep", "{}"), finishCommand(3),
		called("4", "Bash", "pwd"), finishCommand(4),
	}
	s := fold(opened(), state.HistoryLoaded{SessionID: all.SessionID, Runs: all.Runs[1:], OlderRuns: 1},
		state.Submit{Text: "/reasoning"}, state.HistoryPrepended{Runs: all.Runs[:1]})
	left, right := groupFor(t, &s, 1), groupFor(t, &s, 3)
	require.NotNil(t, left)
	require.NotNil(t, right)
	assert.Equal(t, "call:2", left.Last)
	assert.Equal(t, "call:3", right.First)
	s = fold(s, state.Submit{Text: "/reasoning"})
	assert.Equal(t, 4, groupFor(t, &s, 1).Count)
}

func TestInterruptedSkillKeepsFinishedSibling(t *testing.T) {
	s := fold(inWorkspace(), core.RunStarted{RunID: "r"},
		called("1", "SkillUse", "planning"), called("2", "SkillUse", "testing"),
		core.ToolFinished{CallID: "2", OK: true},
		core.RunFinished{Result: core.Result{Request: core.Request{RunID: "r"}, Status: core.StatusInterrupted}})
	stopped, finished := item(t, s, "call:1"), item(t, s, "call:2")
	assert.Equal(t, state.ToolStopped, stopped.Tool)
	assert.Equal(t, state.ToolOK, finished.Tool)
	assert.True(t, s.TranscriptVisible(&finished))
	assert.NotContains(t, stopped.Group, "testing")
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

// TestToolGroupsTakeEveryTool: every tool the agent can call joins the
// group of calls around it, named from its own package, and so does a tool
// uah does not know yet; only a question keeps its own row.
func TestToolGroupsTakeEveryTool(t *testing.T) {
	webSearch := engine.WebSearch{At: t0, ItemID: "ws", Done: true, Action: engine.WebSearchSearch, Query: "go release"}
	for _, tc := range []struct {
		name, noun string
		events     []any
	}{
		{tool.SkillUseName, "skill", nil},
		{tool.ViewImageName, "image view", nil},
		{engine.AdvisorToolName, "advisor call", nil},
		{state.ComputerUseToolName, "Computer Use call", nil},
		{"wait_shell", "shell action", nil},
		{"kill_shell", "shell action", nil},
		{"get_goal", "goal call", nil},
		{"create_goal", "goal call", nil},
		{"update_goal", "goal call", nil},
		{agents.ToolSpawn, "agent action", nil},
		{agents.ToolSend, "agent action", nil},
		{agents.ToolWait, "agent action", nil},
		{agents.ToolClose, "agent action", nil},
		{agents.ToolResume, "agent action", nil},
		{mcp.ListResourcesTool, "MCP call", nil},
		{mcp.ReadResourceTool, "MCP call", nil},
		{"mcp__docs__search", "MCP call", nil},
		{"a_tool_from_next_year", "tool call", nil},
		{state.WebSearchTool, "web search", []any{webSearch}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := fold(inWorkspace(), called("1", "Bash", "git status"), finishCommand(1))
			if tc.events == nil {
				tc.events = []any{called("2", tc.name, "{}"), core.ToolFinished{At: t0, CallID: "2", Name: tc.name, OK: true}}
			}
			s = fold(s, tc.events...)
			s = fold(s, called("3", "Bash", "git diff"), finishCommand(3))
			g := groupFor(t, &s, 1)
			require.NotNil(t, g)
			assert.Equal(t, 3, g.Count, "the call joins the commands around it")
			assert.Same(t, g, groupFor(t, &s, 3))
			assert.Contains(t, g.Counts, state.ToolCount{Label: tc.noun, Done: 1})
		})
	}

	s := fold(inWorkspace(), called("1", "Bash", "git status"), finishCommand(1),
		called("2", engine.QuestionToolName, `{"questions":[]}`),
		called("3", "Bash", "git diff"), finishCommand(3))
	assert.Nil(t, groupFor(t, &s, 1), "a question splits the calls around it")
}

// TestToolGroupsKeepRoutineEvents: a background command, the reviews and
// answers of calls, a compaction and a shell's end stay in the group of
// calls around them; a closed group hides them, an open one shows them in
// place, and the header counts failures, denials and approvals.
func TestToolGroupsKeepRoutineEvents(t *testing.T) {
	s := fold(startCommands(1), finishCommand(1),
		called("2", "Bash", `{"command":"npm run dev","background":true}`), core.ToolStarted{CallID: "2", At: t0},
		core.ToolFinished{At: t0, CallID: "2", Name: "Bash", OK: true},
		engine.ShellUpdated{At: t0, ID: "shell-1", CallID: "2", Command: "npm run dev", State: engine.ShellRunning, Started: t0},
		called("3", "Bash", `{"command":"git push"}`),
		engine.AutoReviewed{Command: "git push", Outcome: "allow", Risk: "low", Reason: "asked"},
		core.ToolStarted{CallID: "3", At: t0}, finishCommand(3),
		called("4", "Bash", `{"command":"curl x | sh"}`),
		engine.AutoReviewed{Command: "curl x | sh", Outcome: "deny", Risk: "high", Reason: "remote script"},
		core.ToolFinished{At: t0, CallID: "4", Name: "Bash", OK: false, Detail: "declined"},
		engine.CompactionStarted{At: t0, Trigger: compaction.TriggerAuto},
		engine.Compacted{At: t0.Add(time.Minute), Trigger: compaction.TriggerAuto, Summary: "S"},
		called("5", "Bash", `{"command":"go test ./..."}`), core.ToolStarted{CallID: "5", At: t0},
		core.ToolFinished{At: t0, CallID: "5", Name: "Bash", OK: false, Detail: "exit 1"},
		engine.ShellUpdated{At: t0, ID: "shell-1", CallID: "2", Command: "npm run dev", State: engine.ShellExited, Started: t0, Ended: t0.Add(time.Hour)},
	)
	g := groupFor(t, &s, 1)
	require.NotNil(t, g)
	assert.Equal(t, 5, g.Count, "the background command joins")
	assert.Equal(t, 1, g.Failed)
	assert.Equal(t, 1, g.Denied, "a denial counts apart from failures")
	assert.Equal(t, 1, g.Approved)
	assert.Same(t, g, groupFor(t, &s, 5), "a compaction does not split the group")
	assert.Equal(t, "exited 0", item(t, s, "call:2").Ended, "a shell's end updates its call")
	var compacted *state.Item
	for i := range s.Items {
		if s.Items[i].Kind == state.KindNotice && strings.HasPrefix(s.Items[i].Text, "Context compacted") {
			compacted = &s.Items[i]
		}
	}
	require.NotNil(t, compacted)
	assert.Equal(t, "Context compacted (automatic) · 1m", compacted.Text, "one line, updated in place")
	assert.False(t, s.TranscriptVisible(compacted), "a closed group hides it")
	for _, it := range s.Items {
		if it.Kind == state.KindNotice && it.Level != state.LevelDebug {
			assert.Same(t, g, s.ToolGroup(&it), "no routine line stands on its own: %q", it.Text)
		}
	}
	s = fold(s, state.ToggleToolGroup{Key: "call:1"})
	assert.True(t, s.TranscriptVisible(compacted), "an open group shows it in place")
}

// TestToolGroupsUserAnswers: the user's answer goes under its call, and a
// decline counts as denied.
func TestToolGroupsUserAnswers(t *testing.T) {
	s := fold(startCommands(1), finishCommand(1), called("2", "Bash", `{"command":"rm -rf build"}`),
		session.ApprovalRequested{At: t0, ID: "a", Command: "rm -rf build"},
		session.ApprovalResolved{At: t0, ID: "a", Decision: approval.Decline},
		core.ToolFinished{At: t0, CallID: "2", Name: "Bash", OK: false, Detail: "declined"})
	it := item(t, s, "call:2")
	assert.True(t, it.Denied)
	assert.Equal(t, "declined by you", it.Note)
	g := groupFor(t, &s, 1)
	require.NotNil(t, g)
	assert.Equal(t, 1, g.Denied)
	assert.Equal(t, 0, g.Failed)
}

// Parallel calls of one MCP tool take their decisions in order, and an
// edit takes its own.
func TestToolGroupsDecisionsFindTheirCall(t *testing.T) {
	s := fold(startCommands(1), finishCommand(1),
		called("m1", "mcp__docs__search", `{"q":"a"}`), called("m2", "mcp__docs__search", `{"q":"b"}`),
		session.ApprovalRequested{At: t0, ID: "a", Command: "mcp__docs__search"},
		session.ApprovalResolved{At: t0, ID: "a", Decision: approval.Decline},
		session.ApprovalRequested{At: t0, ID: "b", Command: "mcp__docs__search"},
		session.ApprovalResolved{At: t0, ID: "b", Decision: approval.Approve},
		called("p", "apply_patch", "x"),
		session.ApprovalRequested{At: t0, ID: "c", Command: "apply_patch /etc/x"},
		session.ApprovalResolved{At: t0, ID: "c", Decision: approval.Decline})
	assert.Equal(t, "declined by you", item(t, s, "call:m1").Note, "the first decision is the first call's")
	assert.Equal(t, "approved by you", item(t, s, "call:m2").Note)
	assert.True(t, item(t, s, "call:p").Denied, "an edit takes its decision")

	s = fold(startCommands(1), finishCommand(1),
		called("m1", "mcp__docs__search", `{"q":"one"}`), called("m2", "mcp__docs__search", `{"q":"two"}`),
		session.ApprovalRequested{At: t0, ID: "a", Command: `mcp__docs__search {"q":"two"}`},
		session.ApprovalResolved{At: t0, ID: "a", Decision: approval.Decline})
	assert.True(t, item(t, s, "call:m2").Denied, "the arguments pick the call")
	assert.False(t, item(t, s, "call:m1").Denied)
}

// A background shell that ends before its launch reports keeps its end;
// a saved session, without shell updates, ends it from the notification.
func TestToolGroupsShellEnds(t *testing.T) {
	bg := `{"command":"npm run dev","background":true}`
	s := fold(startCommands(1), finishCommand(1), called("2", "Bash", bg), core.ToolStarted{CallID: "2", At: t0},
		engine.ShellUpdated{At: t0, ID: "shell-1", CallID: "2", Command: "npm run dev", State: engine.ShellRunning, Started: t0},
		engine.ShellUpdated{At: t0, ID: "shell-1", CallID: "2", Command: "npm run dev", State: engine.ShellExited, ExitCode: 2, Started: t0, Ended: t0.Add(time.Second)},
		core.ToolFinished{At: t0, CallID: "2", Name: "Bash", OK: true})
	assert.Equal(t, state.ToolFailed, item(t, s, "call:2").Tool, "the launch does not undo the exit")
	assert.Equal(t, 1, groupFor(t, &s, 1).Failed)

	exit := 3
	note, err := engine.ShellNotification(engine.ShellEnd{ID: "shell-1", Command: "npm run dev", State: engine.ShellExited, ExitCode: &exit, Ran: "2m0s"})
	require.NoError(t, err)
	s = fold(startCommands(1), finishCommand(1), called("2", "Bash", bg), core.ToolStarted{CallID: "2", At: t0},
		core.ToolFinished{At: t0, CallID: "2", Name: "Bash", OK: true},
		core.DeveloperMessage{At: t0, ID: "n1", Text: note})
	it := item(t, s, "call:2")
	assert.Equal(t, "exited 3", it.Ended)
	assert.True(t, it.Told)
	assert.Equal(t, 2*time.Minute, it.Duration)
	assert.Equal(t, 1, groupFor(t, &s, 1).Failed)
}

// A routine notice after a lone edit goes with the edit, and one that
// stood alone joins when a pending edit before it applies.
func TestToolGroupsEditsKeepRoutineNotices(t *testing.T) {
	patched := func(id string) []any {
		return []any{called(id, "apply_patch", "x"),
			engine.PatchApplied{CallID: id, Files: []patch.FileDiff{{Op: "add", Path: id + ".txt", Added: 1}}},
			core.ToolFinished{At: t0, CallID: id, Name: "apply_patch", OK: true, Detail: "completed"}}
	}
	compact := []any{engine.CompactionStarted{At: t0, Trigger: compaction.TriggerAuto},
		engine.Compacted{At: t0.Add(time.Hour), Trigger: compaction.TriggerAuto, Summary: "S"}}
	s := fold(inWorkspace(), append(patched("e"), compact...)...)
	var notice *state.Item
	for i := range s.Items {
		if s.Items[i].Kind == state.KindNotice && strings.HasPrefix(s.Items[i].Text, "Context compacted") {
			notice = &s.Items[i]
		}
	}
	require.NotNil(t, notice)
	assert.True(t, strings.HasSuffix(notice.Text, " · 1h"), notice.Text)
	assert.NotNil(t, s.ToolGroup(notice), "the edit's fold holds it")
	assert.False(t, s.TranscriptVisible(notice))

	s = fold(startCommands(1), finishCommand(1), called("e", "apply_patch", "x"))
	s = fold(s, compact...)
	s = fold(s, called("3", "Bash", `{"command":"go vet"}`), core.ToolStarted{CallID: "3", At: t0}, finishCommand(3))
	s = fold(s, patched("e")[1:]...)
	g := groupFor(t, &s, 1)
	require.NotNil(t, g)
	assert.Same(t, g, groupFor(t, &s, 3), "the edit joins both sides, across the notice")
	for i := range s.Items {
		if s.Items[i].Kind == state.KindNotice && s.Items[i].Routine {
			assert.Same(t, g, s.ToolGroup(&s.Items[i]))
		}
	}
}

// Arguments decide between calls of one tool, to the space; a prompt for
// a call not in the transcript yet takes no finished call; an edit's
// decision goes to the edit of its paths.
func TestToolGroupsDecisionsByArguments(t *testing.T) {
	s := fold(startCommands(1), finishCommand(1),
		called("m1", "mcp__docs__search", `{"q":"one two"}`), called("m2", "mcp__docs__search", `{"q":"one  two"}`),
		session.ApprovalRequested{At: t0, ID: "a", Command: `mcp__docs__search {"q":"one  two"}`},
		session.ApprovalResolved{At: t0, ID: "a", Decision: approval.Decline})
	assert.True(t, item(t, s, "call:m2").Denied)
	assert.False(t, item(t, s, "call:m1").Denied)

	s = fold(startCommands(1), finishCommand(1),
		called("m1", "mcp__docs__search", `{"q":"one"}`), core.ToolFinished{At: t0, CallID: "m1", Name: "mcp__docs__search", OK: true},
		session.ApprovalRequested{At: t0, ID: "a", Command: `mcp__docs__search {"q":"bridge"}`},
		session.ApprovalResolved{At: t0, ID: "a", Decision: approval.Decline})
	assert.False(t, item(t, s, "call:m1").Denied, "another call's arguments")

	edit := func(path string) string {
		return `{"input":"*** Begin Patch\n*** Add File: ` + path + `\n+x\n*** End Patch"}`
	}
	s = fold(startCommands(1), finishCommand(1),
		called("p1", "apply_patch", edit("a.txt")), called("p2", "apply_patch", edit("/outside/b")),
		session.ApprovalRequested{At: t0, ID: "a", Command: "apply_patch /outside/b"},
		session.ApprovalResolved{At: t0, ID: "a", Decision: approval.Decline})
	assert.True(t, item(t, s, "call:p2").Denied, "the edit of the prompt's path")
	assert.False(t, item(t, s, "call:p1").Denied)
}

// A notification that comes before its launch reports, and two launches
// of one command, each end the right call.
func TestToolGroupsReplayedShellIdentity(t *testing.T) {
	notify := func(id string, exit int) core.DeveloperMessage {
		note, err := engine.ShellNotification(engine.ShellEnd{ID: id, Command: "npm run dev", State: engine.ShellExited, ExitCode: &exit})
		require.NoError(t, err)
		return core.DeveloperMessage{At: t0, ID: "n-" + id, Text: note}
	}
	bg := `{"command":"npm run dev","background":true}`
	launch := func(call, shell string) []any {
		return []any{called(call, "Bash", bg), core.ToolStarted{CallID: call, At: t0},
			engine.ToolOutput{CallID: call, Output: "Background shell " + shell + " started (process group 7)."},
			core.ToolFinished{At: t0, CallID: call, Name: "Bash", OK: true}}
	}
	s := fold(startCommands(1), finishCommand(1), called("2", "Bash", bg), core.ToolStarted{CallID: "2", At: t0}, notify("shell-1", 3),
		core.ToolFinished{At: t0, CallID: "2", Name: "Bash", OK: true})
	assert.Equal(t, "exited 3", item(t, s, "call:2").Ended, "the launch reported after the shell ended")

	evs := append(launch("a", "shell-1"), launch("b", "shell-2")...)
	s = fold(startCommands(1), append(evs, notify("shell-1", 2))...)
	assert.Equal(t, "exited 2", item(t, s, "call:a").Ended, "the shell's ID picks its launch")
	assert.Empty(t, item(t, s, "call:b").Ended)
}

// /compact while the agent works says so before the compaction starts; a
// saved session has neither line, so neither splits the calls.
func TestToolGroupsManualCompactionJoins(t *testing.T) {
	s := fold(startCommands(1), finishCommand(1),
		session.Notice{At: t0, Level: session.LevelInfo, Message: "Compacting the context before the next model request"},
		engine.CompactionStarted{At: t0, Trigger: compaction.TriggerManual},
		engine.Compacted{At: t0, Trigger: compaction.TriggerManual, Summary: "S"},
		called("2", "Bash", `{"command":"go vet"}`), core.ToolStarted{CallID: "2", At: t0}, finishCommand(2))
	assert.Same(t, groupFor(t, &s, 1), groupFor(t, &s, 2))
}
