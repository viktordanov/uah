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
	uaharness "github.com/viktordanov/uah-core/run/harness"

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

// TestToolGroupsKeepRoutineEvents: a background command, decisions, a
// compaction and a shell's end stay in the group of calls around them as
// rows of their own; a closed group hides them, an open one shows them in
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
		core.ToolFinished{At: t0, CallID: "4", Name: "Bash", OK: false, Detail: "not run: remote script"},
		engine.CompactionStarted{At: t0, Trigger: compaction.TriggerAuto},
		engine.Compacted{At: t0.Add(time.Minute), Trigger: compaction.TriggerAuto, Summary: "S"},
		called("5", "Bash", `{"command":"go test ./..."}`), core.ToolStarted{CallID: "5", At: t0},
		core.ToolFinished{At: t0, CallID: "5", Name: "Bash", OK: false, Detail: "exit 1"},
		engine.ShellUpdated{At: t0, ID: "shell-1", CallID: "2", Command: "npm run dev", State: engine.ShellExited, ExitCode: 2, Started: t0, Ended: t0.Add(time.Hour)},
	)
	g := groupFor(t, &s, 1)
	require.NotNil(t, g)
	assert.Equal(t, 5, g.Count, "the background command joins")
	assert.Equal(t, 1, g.Failed, "neither a refused call nor a shell's end is a failure")
	assert.Equal(t, 1, g.Denied, "the denial's row")
	assert.Equal(t, 1, g.Approved, "the auto-approval under its call")
	assert.Same(t, g, groupFor(t, &s, 5), "no routine row splits the group")
	assert.Equal(t, "auto-approved · low risk · asked", item(t, s, "call:3").Note)
	assert.Equal(t, state.ToolOK, item(t, s, "call:2").Tool, "the launch stays as it ran")
	var compacted, ended, denied *state.Item
	for i := range s.Items {
		switch it := &s.Items[i]; {
		case strings.HasPrefix(it.Text, "Context compacted"):
			compacted = it
		case strings.HasPrefix(it.Text, "background shell shell-1 exited 2"):
			ended = it
		case strings.HasPrefix(it.Text, "auto-review denied"):
			denied = it
		}
	}
	require.NotNil(t, compacted)
	require.NotNil(t, ended)
	require.NotNil(t, denied)
	assert.Equal(t, "Context compacted (automatic) · 1m", compacted.Text, "one line, updated in place")
	for _, it := range []*state.Item{compacted, ended, denied} {
		assert.Same(t, g, s.ToolGroup(it), it.Text)
		assert.False(t, s.TranscriptVisible(it), "a closed group hides it: %q", it.Text)
	}
	s = fold(s, state.ToggleToolGroup{Key: "call:1"})
	for _, it := range []*state.Item{compacted, ended, denied} {
		assert.True(t, s.TranscriptVisible(it), "an open group shows it in place: %q", it.Text)
	}
}

// TestToolGroupsUserAnswers: the user's answers are rows of the group; a
// decline counts as denied and an approval as approved.
func TestToolGroupsUserAnswers(t *testing.T) {
	s := fold(startCommands(1), finishCommand(1), called("2", "Bash", `{"command":"rm -rf build"}`),
		session.ApprovalRequested{At: t0, ID: "a", Command: "rm -rf build"},
		session.ApprovalResolved{At: t0, ID: "a", Decision: approval.Decline},
		core.ToolFinished{At: t0, CallID: "2", Name: "Bash", OK: false, Detail: "not run"},
		called("3", "Bash", `{"command":"git push"}`),
		session.ApprovalRequested{At: t0, ID: "b", Command: "git push"},
		session.ApprovalResolved{At: t0, ID: "b", Decision: approval.Approve},
		core.ToolStarted{CallID: "3", At: t0}, finishCommand(3))
	assert.Empty(t, item(t, s, "call:2").Note, "nothing is attached to the call")
	g := groupFor(t, &s, 1)
	require.NotNil(t, g)
	assert.Same(t, g, groupFor(t, &s, 3))
	assert.Equal(t, 1, g.Denied)
	assert.Equal(t, 1, g.Approved)
	var rows []string
	for i := range s.Items {
		if it := &s.Items[i]; it.Kind == state.KindNotice && it.Routine {
			assert.Same(t, g, s.ToolGroup(it))
			rows = append(rows, it.Level+" "+it.Text)
		}
	}
	assert.Equal(t, []string{"warning declined: rm -rf build", "info approved: git push"}, rows)
}

// A background shell's end and the agent's notification of it are rows of
// the group they come in, matched to nothing; neither counts.
func TestToolGroupsShellEnds(t *testing.T) {
	exit := 3
	note, err := engine.ShellNotification(engine.ShellEnd{ID: "shell-1", Command: "npm run dev", State: engine.ShellExited, ExitCode: &exit, Ran: "2m0s"})
	require.NoError(t, err)
	s := fold(startCommands(1), finishCommand(1),
		called("2", "Bash", `{"command":"npm run dev","background":true}`), core.ToolStarted{CallID: "2", At: t0},
		engine.ShellUpdated{At: t0, ID: "shell-1", CallID: "2", Command: "npm run dev", State: engine.ShellRunning, Started: t0},
		core.ToolFinished{At: t0, CallID: "2", Name: "Bash", OK: true},
		engine.ShellUpdated{At: t0, ID: "shell-1", CallID: "2", Command: "npm run dev", State: engine.ShellExited, ExitCode: 3, Started: t0, Ended: t0.Add(2 * time.Minute)},
		core.DeveloperMessage{At: t0, ID: "n1", Text: note},
		called("3", "Bash", `{"command":"go vet"}`), core.ToolStarted{CallID: "3", At: t0}, finishCommand(3))
	g := groupFor(t, &s, 1)
	require.NotNil(t, g)
	assert.Same(t, g, groupFor(t, &s, 3), "the rows do not split the group")
	assert.Equal(t, 3, g.Count)
	assert.Zero(t, g.Failed)
	assert.Equal(t, state.ToolOK, item(t, s, "call:2").Tool)
	told := item(t, s, "msg:n1")
	assert.True(t, told.Routine)
	assert.Equal(t, "the agent was told that background shell shell-1 exited", told.Text)
	assert.Same(t, g, s.ToolGroup(&told))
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

// A rebuild counts a decision row once: the call before it takes it in,
// and the row's own turn finds it there.
func TestToolGroupsRegroupCountsDecisionsOnce(t *testing.T) {
	s := fold(startCommands(1), finishCommand(1), called("2", "Bash", `{"command":"rm -rf build"}`),
		session.ApprovalRequested{At: t0, ID: "a", Command: "rm -rf build"},
		session.ApprovalResolved{At: t0, ID: "a", Decision: approval.Decline},
		core.ToolFinished{At: t0, CallID: "2", Name: "Bash", OK: false, Detail: "not run: the user declined this command"},
		called("3", "Bash", `{"command":"go vet"}`), core.ToolStarted{CallID: "3", At: t0}, finishCommand(3))
	require.Equal(t, 1, groupFor(t, &s, 1).Denied)
	s = openConfig(t, s, "Group file edits")
	s, _ = apply(s, state.ConfigEnter{})
	s, _ = apply(s, state.ConfigEnter{})
	g := groupFor(t, &s, 1)
	require.NotNil(t, g)
	assert.Same(t, g, groupFor(t, &s, 3))
	assert.Equal(t, 1, g.Denied)
	assert.Zero(t, g.Failed, "the declined call never ran")
}

// A call ID a later run uses again does not join the earlier run's calls.
func TestToolGroupsReusedCallStaysOutOfTheEarlierRun(t *testing.T) {
	s := fold(inWorkspace(), core.RunStarted{At: t0, RunID: "r1", SessionID: "s"},
		core.UserMessage{At: t0, ID: "m1", Text: "go"},
		called("1", "Bash", `{"command":"go build"}`), finishCommand(1),
		called("2", "Bash", `{"command":"go vet"}`), finishCommand(2),
		called("3", "Bash", `{"command":"go test"}`), finishCommand(3),
		core.AssistantMessage{At: t0, Text: "Done.", Final: true},
		core.RunFinished{At: t0, Result: core.Result{Request: core.Request{RunID: "r1", SessionID: "s"}, Status: core.StatusOK}})
	s = fold(s, core.RunStarted{At: t0, RunID: "r2", SessionID: "s"}, called("2", "Bash", `{"command":"go generate"}`))
	again := item(t, s, "call:2")
	assert.Nil(t, s.RunFold(&again))
	assert.True(t, s.TranscriptVisible(&again), "the new run's call shows")
	g := groupFor(t, &s, 1)
	if g != nil {
		assert.NotSame(t, g, s.ToolGroup(&again))
	}
}

// A report about a saved compaction leaves the compaction under way alone.
func TestToolGroupsStaleCompactionReport(t *testing.T) {
	s := fold(startCommands(1), finishCommand(1),
		engine.CompactionStarted{At: t0, Trigger: compaction.TriggerAuto},
		engine.Compacted{At: t0, Trigger: compaction.TriggerAuto, Err: "the saved compaction no longer matches the session; compacting the full history again", Stale: true},
		engine.Compacted{At: t0.Add(time.Minute), Trigger: compaction.TriggerAuto, Summary: "S"})
	var texts []string
	for _, it := range s.Items {
		if it.Kind == state.KindNotice && it.Level != state.LevelDebug {
			texts = append(texts, it.Text)
		}
	}
	assert.Contains(t, texts, "Context compacted (automatic) · 1m", "the compaction's line ends in place")
	assert.Len(t, texts, 2)
}

// A bridge call the engine refused is not a failure either.
func TestToolGroupsRefusedBridgeCall(t *testing.T) {
	s := fold(startCommands(1), finishCommand(1),
		engine.ToolBridgeCalled{At: t0, Name: "mcp__docs__search", Arguments: "{}", Error: "not run: the user declined the MCP tool mcp__docs__search"},
		called("2", "Bash", `{"command":"go vet"}`), core.ToolStarted{CallID: "2", At: t0}, finishCommand(2))
	g := groupFor(t, &s, 1)
	require.NotNil(t, g)
	assert.Zero(t, g.Failed)
}

// An imported prior run has no ID, and is a run all the same: a later
// run's call with an ID it used stays out of its groups.
func TestToolGroupsReusedCallAfterAPriorRun(t *testing.T) {
	s := fold(inWorkspace(), core.RunStarted{At: t0, SessionID: "s"},
		called("1", "Bash", `{"command":"go build"}`), finishCommand(1),
		called("2", "Bash", `{"command":"go vet"}`), finishCommand(2),
		called("3", "Bash", `{"command":"go test"}`), finishCommand(3),
		core.AssistantMessage{At: t0, Text: "Done.", Final: true},
		core.RunFinished{At: t0, Result: core.Result{Request: core.Request{SessionID: "s"}, Status: core.StatusOK}})
	s = fold(s, core.RunStarted{At: t0, RunID: "r2", SessionID: "s"}, called("2", "Bash", `{"command":"go generate"}`))
	again := item(t, s, "call:2")
	assert.True(t, s.TranscriptVisible(&again), "the new run's call shows")
	if g := groupFor(t, &s, 1); g != nil {
		assert.NotSame(t, g, s.ToolGroup(&again))
	}
}

// A page that drops a duplicate skill call takes its name off the joined
// line.
func TestToolGroupsDroppedSkillLeavesTheLine(t *testing.T) {
	run := func(id string, calls ...core.Event) session.LoadedRun {
		evs := append([]core.Event{core.UserMessage{At: t0, ID: "u-" + id, Text: id}}, calls...)
		return session.LoadedRun{Record: uaharness.RunRecord{Complete: true, Result: core.Result{Request: core.Request{RunID: id, SessionID: "s"}, Status: core.StatusOK}},
			Events: append(evs, core.AssistantMessage{At: t0, Text: "Done " + id, Final: true})}
	}
	skill := func(id, name string) []core.Event {
		return []core.Event{called(id, "SkillUse", `{"name":"`+name+`"}`), core.ToolFinished{At: t0, CallID: id, OpID: id, OK: true}}
	}
	s, _ := apply(opened(), state.HistoryLoaded{SessionID: "s", Runs: []session.LoadedRun{run("new", skill("2", "testing")...)}, OlderRuns: 1})
	s, _ = apply(s, state.HistoryPrepended{Runs: []session.LoadedRun{run("old", append(skill("1", "planning"), skill("2", "testing")...)...)}})
	assert.Empty(t, item(t, s, "call:1").Group, "planning alone")
}

// A report about a saved compaction leaves the wait on the compaction
// under way.
func TestToolGroupsStaleCompactionKeepsTheWait(t *testing.T) {
	s := fold(inWorkspace(), core.RunStarted{At: t0, RunID: "r1", SessionID: "s"},
		engine.CompactionStarted{At: t0, Trigger: compaction.TriggerAuto})
	require.NotNil(t, s.Live)
	aside := s.Live.Aside
	require.NotNil(t, aside)
	s = fold(s, engine.Compacted{At: t0, Trigger: compaction.TriggerAuto, Err: "stale", Stale: true})
	assert.Equal(t, aside, s.Live.Aside)
}

// A call ID used again for a skill that joins the one before it counts
// once through the rebuild.
func TestToolGroupsReusedSkillCountsOnce(t *testing.T) {
	s := fold(startCommands(1), finishCommand(1),
		called("a", "Bash", `{"command":"curl x | sh"}`),
		engine.AutoReviewed{Command: "curl x | sh", Outcome: "deny", Risk: "high", Reason: "no"},
		core.ToolFinished{At: t0, CallID: "a", Name: "Bash", OK: false, Detail: "not run: denied"},
		called("b", "SkillUse", `{"name":"one"}`), core.ToolFinished{At: t0, CallID: "b", OpID: "b", OK: true},
		called("a", "SkillUse", `{"name":"two"}`), core.ToolFinished{At: t0, CallID: "a", OpID: "a", OK: true})
	g := groupFor(t, &s, 1)
	require.NotNil(t, g)
	assert.Equal(t, 3, g.Count, "call 1 and the two skills")
	assert.Zero(t, g.Active())
}

// A skill line whose middle call became another tool gives the calls after
// it their own lines back.
func TestToolGroupsBrokenSkillLine(t *testing.T) {
	s := inWorkspace()
	s.NoToolGroups = true
	s = fold(s, core.RunStarted{At: t0, RunID: "r1", SessionID: "s"})
	for _, c := range []struct{ id, name string }{{"a", "one"}, {"b", "two"}, {"c", "three"}} {
		s = fold(s, called(c.id, "SkillUse", `{"name":"`+c.name+`"}`), core.ToolFinished{At: t0, CallID: c.id, OpID: c.id, OK: true})
	}
	require.Equal(t, "call:a", item(t, s, "call:c").MergedInto)
	s = fold(s, called("b", "Bash", `{"command":"go vet"}`))
	assert.Empty(t, item(t, s, "call:c").MergedInto)
	c := item(t, s, "call:c")
	assert.True(t, s.TranscriptVisible(&c))
	assert.Equal(t, []string(nil), item(t, s, "call:a").Group)
}

// A command's own output that reads like a refusal is still a failure;
// a declined Computer Use request is not.
func TestToolGroupsRefusalsByTheirSource(t *testing.T) {
	s := fold(startCommands(1), finishCommand(1),
		called("2", "Bash", `{"command":"make test"}`), core.ToolStarted{CallID: "2", At: t0},
		core.ToolFinished{At: t0, CallID: "2", Name: "Bash", OK: false, Detail: "exit 2"},
		engine.ToolOutput{CallID: "2", Error: "not run: unit tests"})
	g := groupFor(t, &s, 1)
	require.NotNil(t, g)
	assert.Equal(t, 1, g.Failed, "the command failed")

	s = fold(startCommands(1), finishCommand(1),
		called("3", "computer_use", `{"action":"click"}`),
		core.ToolFinished{At: t0, CallID: "3", Name: "computer_use", OK: false, Detail: "failed"},
		engine.ToolOutput{CallID: "3", Error: "computer use not approved; stop and ask the user how to proceed"})
	g = groupFor(t, &s, 1)
	require.NotNil(t, g)
	assert.Zero(t, g.Failed, "the declined request did not run")
}

// An edit kept apart from other calls still holds its own decision.
func TestToolGroupsEditApartKeepsItsDecision(t *testing.T) {
	s := inWorkspace()
	s.NoEditGroups = true
	s = fold(s, called("p", "apply_patch", "x"),
		session.ApprovalRequested{At: t0, ID: "a", Command: "apply_patch /work/b/a.txt"},
		session.ApprovalResolved{At: t0, ID: "a", Decision: approval.ApproveGrant},
		engine.PatchApplied{CallID: "p", Files: []patch.FileDiff{{Op: "add", Path: "a.txt", Added: 1}}},
		core.ToolFinished{At: t0, CallID: "p", Name: "apply_patch", OK: true, Detail: "completed"},
		called("2", "Bash", `{"command":"go vet"}`), core.ToolStarted{CallID: "2", At: t0}, finishCommand(2))
	g := s.ToolGroup(&s.Items[s.Order("call:p")])
	require.NotNil(t, g)
	assert.Equal(t, 1, g.Approved)
	assert.Equal(t, 1, g.Count, "no call joins the edit")
	for i := range s.Items {
		if it := &s.Items[i]; it.Kind == state.KindNotice && it.Routine {
			assert.Same(t, g, s.ToolGroup(it))
			assert.False(t, s.TranscriptVisible(it))
		}
	}
}

// A declined desktop script is a denial, not a failure.
func TestToolGroupsDeclinedDesktopScript(t *testing.T) {
	s := fold(startCommands(1), finishCommand(1),
		called("2", "Bash", `{"command":"osascript x","computer_use":true}`),
		session.ApprovalRequested{At: t0, ID: "a", Command: "osascript x"},
		session.ApprovalResolved{At: t0, ID: "a", Decision: approval.Decline},
		core.ToolFinished{At: t0, CallID: "2", Name: "Bash", OK: false, Detail: "computer use from this command not approved"})
	g := groupFor(t, &s, 1)
	require.NotNil(t, g)
	assert.Zero(t, g.Failed)
	assert.Equal(t, 1, g.Denied)
}

// Showing reasoning splits an edit kept apart from the notice after the
// summary.
func TestToolGroupsReasoningSplitsAnEditApart(t *testing.T) {
	s := inWorkspace()
	s.NoEditGroups = true
	s = fold(s, called("p", "apply_patch", "x"),
		engine.PatchApplied{CallID: "p", Files: []patch.FileDiff{{Op: "add", Path: "a.txt", Added: 1}}},
		core.ToolFinished{At: t0, CallID: "p", Name: "apply_patch", OK: true, Detail: "completed"},
		core.ReasoningSummary{At: t0, Text: "Compact next."},
		engine.CompactionStarted{At: t0, Trigger: compaction.TriggerAuto},
		engine.Compacted{At: t0.Add(time.Minute), Trigger: compaction.TriggerAuto, Summary: "S"})
	compacted := func() state.Item {
		for _, it := range s.Items {
			if strings.HasPrefix(it.Text, "Context compacted") {
				return it
			}
		}
		t.Fatal("no compaction line")
		return state.Item{}
	}
	notice := compacted()
	require.NotNil(t, s.ToolGroup(&notice), "hidden reasoning joins them")
	s, _ = apply(s, state.Submit{Text: "/reasoning"})
	notice = compacted()
	assert.Nil(t, s.ToolGroup(&notice))
	assert.True(t, s.TranscriptVisible(&notice), "the summary splits them")
}

// A skill line in a later run that took in a reused call ID loses its name
// when the call's old group is rebuilt.
func TestToolGroupsReusedSkillOutsideTheRebuild(t *testing.T) {
	s := fold(inWorkspace(), core.RunStarted{At: t0, RunID: "r1", SessionID: "s"},
		called("x", "Bash", `{"command":"go vet"}`), core.ToolFinished{At: t0, CallID: "x", Name: "Bash", OK: true},
		core.RunFinished{At: t0, Result: core.Result{Request: core.Request{RunID: "r1", SessionID: "s"}, Status: core.StatusOK}},
		core.RunStarted{At: t0, RunID: "r2", SessionID: "s"},
		called("b", "SkillUse", `{"name":"one"}`), core.ToolFinished{At: t0, CallID: "b", OpID: "b", OK: true},
		called("x", "SkillUse", `{"name":"two"}`))
	if x := item(t, s, "call:x"); x.MergedInto == "" {
		assert.NotContains(t, item(t, s, "call:b").Group, "two", "a name shown once")
	}
}
