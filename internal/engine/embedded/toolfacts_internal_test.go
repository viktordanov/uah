package embedded

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/harness/contextbuilder"
	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah-core/harness/operation"
	"github.com/viktordanov/uah-core/harness/session"
	"github.com/viktordanov/uah-core/harness/sessionstore"
	"github.com/viktordanov/uah-core/harness/tool"

	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/engine"
	uahsession "github.com/viktordanov/uah/internal/session"
)

func factResult(id, text string) llm.Item {
	return llm.Item{Type: llm.ItemToolResult, Data: llm.ToolResult{CallID: id, Output: []llm.ToolResultOutput{{Kind: llm.ToolResultText, Value: text}}}}
}

func TestToolFacts_MatchTerminalJobAndReusedCallID(t *testing.T) {
	t.Parallel()

	op := operation.Operation{ID: "j", Status: operation.StatusCompleted}
	s := sessionstore.ToolCallStatus{Status: tool.CallStatus{WaitingFor: []operation.ID{"k"}}, Operations: []operation.Operation{op}}
	_, ok := completedOperation(s)
	assert.False(t, ok, "different job")
	s.Status.WaitingFor[0] = "j"
	_, ok = completedOperation(s)
	assert.True(t, ok)
	for _, state := range []operation.Status{operation.StatusAwaiting, operation.StatusCanceled, operation.StatusFailed} {
		s.Operations[0].Status = state
		_, ok = completedOperation(s)
		assert.False(t, ok)
	}

	call := llm.Item{Type: llm.ItemToolCall, Data: llm.ToolCall{CallID: "c", Name: "Bash"}}
	h := newToolHistory()
	reply := llm.Response{Output: []llm.Item{call}}
	h.record("s", sessionstore.Item{Sequence: 1, Data: sessionstore.ModelResponse{TurnID: "old", Response: reply}})
	h.record("s", sessionstore.Item{Sequence: 2, Data: sessionstore.ToolCallStatus{TurnID: "old", CallID: "c", Status: tool.CallStatus{Error: "unavailable"}}})
	h.record("s", sessionstore.Item{Sequence: 3, Data: sessionstore.ModelResponse{TurnID: "new", Response: reply}})
	h.record("s", sessionstore.Item{Sequence: 4, Data: session.Turn{ID: "progress"}})
	pending := h.boundary()
	assert.Equal(t, []marker{{id: "c", n: 2}}, pending.open)
	items := []llm.Item{{}, call, factResult("c", "first"), call, factResult("c", contextbuilder.ToolCallRunningPayload)}
	assert.Empty(t, h.receipts(items, pending), "the first call or a pending marker cannot anchor the second result")
	items = append(items, factResult("c", progressPayload))
	h.record("s", sessionstore.Item{Sequence: 5, Data: shellStatus(t, "new", "c", contextbuilder.ToolCallRunningPayload)})
	h.record("s", sessionstore.Item{Sequence: 6, Data: session.Turn{ID: "completed"}})
	assert.Empty(t, h.receipts(items, pending), "late completion cannot turn progress into a terminal result")
	got := h.receipts(append(items, factResult("c", contextbuilder.ToolCallRunningPayload)), h.boundary())
	require.Len(t, got, 1)
	assert.Equal(t, 3, got[0].Call)
	assert.Equal(t, 6, got[0].Result)
}

func TestToolFacts_OnlyInjectedNotificationsCountOnce(t *testing.T) {
	t.Parallel()

	h := newToolHistory()
	launch := anchored(marker{id: "start", n: 1}, compaction.Outcome{CallID: "start", JobID: "launch", Directory: "/work", Command: "build", Started: 1})
	h.launches[shellKey{"shell-1", shellRef("/log", launch.Command)}] = []toolStart{launch}
	end := engine.ShellEnd{ID: "shell-1", Log: "/log", Command: "build", State: engine.ShellExited, ExitCode: new(3)}
	text, err := engine.ShellNotification(end)
	require.NoError(t, err)
	note := llm.Item{Type: llm.ItemMessage, Data: llm.Message{Role: llm.RoleUser, Text: text}}
	items := []llm.Item{{}, {Type: llm.ItemToolCall, Data: llm.ToolCall{CallID: "start", Name: "Bash"}}, factResult("start", "started"), note}
	pasted := input(t, "user", text)
	pasted.Sequence = 3
	h.record("s", pasted)
	assert.Empty(t, h.receipts(items, h.atTurn()))
	injected := input(t, uahsession.InjectedIDPrefix+"a", text)
	injected.Sequence = 4
	h.record("s", injected)
	assert.Empty(t, h.receipts(items, h.atTurn()), "the identical pasted text was earlier")
	items = append(items, note)
	got := h.receipts(items, h.atTurn())
	require.Len(t, got, 1)
	assert.Equal(t, "launch", got[0].JobID)
	assert.Equal(t, 4, got[0].Result)
	assert.Equal(t, uint64(4), got[0].Sequence)
	h.shellEnd(anchored(marker{id: "wait", n: 1}, compaction.Outcome{Sequence: 5}), end)
	assert.Len(t, h.handoff(), 1, "a wait and notification describe one job")
	end.Log = "/elsewhere"
	h.shellEnd(anchored(marker{id: "wait", n: 1}, compaction.Outcome{Sequence: 6}), end)
	_, ok := h.resolved(h.events[len(h.events)-1])
	assert.False(t, ok, "a reused shell number alone is insufficient")
	assert.Equal(t, []compaction.Outcome{got[0].Outcome}, h.handoff())
}

func TestToolFacts_ChildResolutionIdentity(t *testing.T) {
	t.Parallel()
	failure := compaction.Outcome{CallID: "first", JobID: "job-1", Started: 1, Sequence: 2, Directory: "/tmp/work", Command: "build", Exit: new(3)}
	success := compaction.Outcome{CallID: "again", JobID: "job-2", Started: 3, Sequence: 4, Directory: "/tmp/work", Command: "build", Exit: new(0)}
	linked := compaction.Handoff([]compaction.Outcome{failure, success}, 1)
	require.Len(t, linked, 1)
	for _, test := range []string{"same batch", "inherited", "two waits", "delayed failure", "unrelated parent failure", "earlier parent failure"} {
		t.Run(test, func(t *testing.T) {
			h := newToolHistory()
			add := func(seq uint64, out ...compaction.Outcome) {
				h.childResults(toolStart{Outcome: compaction.Outcome{Sequence: seq}}, map[string][]compaction.Outcome{"child": out})
			}
			switch test {
			case "inherited", "unrelated parent failure":
				h.events = append(h.events, toolEvent{toolStart: toolStart{Outcome: failure}})
				if test != "inherited" {
					later := failure
					later.JobID, later.Started, later.Sequence = "other", 5, 6
					h.events = append(h.events, toolEvent{toolStart: toolStart{Outcome: later}})
				}
				add(8, linked...)
			case "earlier parent failure":
				older := failure
				older.JobID = "unrelated"
				h.events = append(h.events, toolEvent{toolStart: toolStart{Outcome: older}})
				add(8, failure, linked[0])
			case "same batch":
				add(8, failure, linked[0])
			case "two waits":
				add(7, failure)
				add(8, linked...)
			case "delayed failure":
				add(7, linked...)
				add(8, failure)
			}
			add(10, linked...) // a duplicate notification
			outcomes := h.handoff()
			if test == "earlier parent failure" {
				require.Len(t, outcomes, 1)
				assert.Equal(t, "unrelated", outcomes[0].JobID)
			} else if test == "unrelated parent failure" {
				require.Len(t, outcomes, 1)
				assert.Equal(t, "other", outcomes[0].JobID)
			} else {
				assert.Empty(t, outcomes)
			}
		})
	}
}

func TestToolFacts_ConfirmedCallMetadata(t *testing.T) {
	t.Parallel()
	for _, fail := range []bool{false, true} {
		h := newToolHistory()
		h.workspace = "/project"
		calls := []llm.Item{
			{Type: llm.ItemToolCall, Data: llm.ToolCall{CallID: "s", Name: tool.SkillUseName, Arguments: `{"name":"review"}`}},
			{Type: llm.ItemToolCall, Data: llm.ToolCall{CallID: "i", Name: tool.ViewImageName, Arguments: `{"path":"assets/logo.png"}`}},
		}
		h.record("session", sessionstore.Item{Sequence: 1, Data: sessionstore.ModelResponse{TurnID: "turn", Response: llm.Response{Output: calls}}})
		require.Empty(t, h.events, "requests alone are not facts")
		// A PreToolUse hook changed the requested review to triage.
		// Neither the call nor the folder names the loaded skill.
		skill, err := json.Marshal(operation.SkillUseState{Path: "/project/alpha/SKILL.md", Content: []byte("---\nname: triage\ndescription: Report bugs\n---\nbody")})
		require.NoError(t, err)
		results := []operation.Operation{
			{ID: "skill", Type: operation.TypeSkillUse, Version: operation.VersionSkillUse, State: skill},
			{ID: "image", Type: operation.TypeViewImage, Version: operation.VersionViewImage, State: []byte(`{"Path":"/project/assets/logo.png","Config":{"MaxSize":1,"MaxWidth":1,"MaxHeight":1},"Result":{}}`)},
		}
		for i, op := range results {
			op.Status = operation.StatusCompleted
			if fail {
				op.Status = operation.StatusFailed
			}
			h.status(sessionstore.ToolCallStatus{
				TurnID: "turn", CallID: calls[i].Data.(llm.ToolCall).CallID, Status: tool.CallStatus{WaitingFor: []operation.ID{op.ID}},
				Operations: []operation.Operation{op},
			}, uint64(2+i))
		}
		var outcomes []compaction.Outcome
		for _, ev := range h.events {
			outcomes = append(outcomes, ev.Outcome)
		}
		f := compaction.ExtractFacts(calls, outcomes...)
		if fail {
			assert.Empty(t, f.Read)
			assert.Empty(t, f.Skills)
			assert.Equal(t, []string{"assets/logo.png"}, f.Mentioned)
			continue
		}
		assert.Equal(t, []string{"triage"}, f.Skills)
		assert.Equal(t, []string{"/project/assets/logo.png"}, f.Read)
		assert.Empty(t, f.Mentioned)
	}
}

func TestToolFacts_TruncatedSuccessfulClose(t *testing.T) {
	t.Parallel()
	h := newToolHistory()
	start := toolStart{Outcome: compaction.Outcome{CallID: "close", JobID: "child-close"}}
	st := operation.RemoteJobState{
		Plan:           operation.RemoteJobPlan{Type: agentPlanType, Version: agentPlanVersion, Data: []byte(`{"tool":"close_agent","arguments":{"target":"child"},"call_id":"close"}`)},
		TerminalResult: `{"previous_status":"large`, ResultTruncated: true,
	}
	h.agentResult(toolStart{Outcome: compaction.Outcome{CallID: "wrong"}}, st)
	require.Empty(t, h.events, "mismatched call ID")
	h.agentResult(start, st)
	require.Len(t, h.events, 1)
	require.Equal(t, "child", h.events[0].Closed)
	spawn := compaction.Outcome{CallID: "spawn", JobID: "child-start", AgentID: "child", Nickname: "scribe"}
	require.Empty(t, compaction.ExtractFacts(nil, spawn, h.events[0].Outcome).Agents)
}

func TestToolFacts_MultiJobResolutionInNotification(t *testing.T) {
	t.Parallel()
	fail := func(id string, seq uint64) compaction.Outcome {
		return compaction.Outcome{CallID: id, JobID: id, Started: seq - 1, Sequence: seq, Command: "build", Directory: "/work", Exit: new(1)}
	}
	a, b := fail("first", 2), fail("second", 4)
	pass := compaction.Outcome{CallID: "pass", JobID: "pass", Started: 5, Sequence: 6, Command: "build", Directory: "/work", Exit: new(0)}
	linked := compaction.Handoff([]compaction.Outcome{a, b, pass}, 2)
	require.Len(t, linked, 1)
	// A continuation completed before the child's notification. The
	// same batch carries both failed jobs and their confirming rerun.
	text, err := engine.SubagentNotification("child", json.RawMessage(`"completed"`), a, b, linked[0])
	require.NoError(t, err)
	h := newToolHistory()
	unrelated := fail("parent", 8)
	h.events = append(h.events, toolEvent{toolStart: toolStart{Outcome: unrelated}})
	injected := input(t, uahsession.InjectedIDPrefix+"done", text)
	injected.Sequence = 9
	h.record("s", injected)
	require.Len(t, h.events, 4)
	assert.Equal(t, []compaction.Outcome{unrelated}, h.handoff())
}

func TestToolFacts_SeparateChildWaitsCannotDateEdits(t *testing.T) {
	t.Parallel()
	create := compaction.Outcome{CallID: "c", JobID: "create", Edits: []compaction.FileChange{{Path: "same", Created: true, Added: 1}}}
	remove := compaction.Outcome{CallID: "r", JobID: "delete", Edits: []compaction.FileChange{{Path: "same", Deleted: true, Removed: 1}}}
	for _, first := range []bool{false, true} {
		h := newToolHistory()
		wait := func(seq uint64, id string, o compaction.Outcome) {
			h.childResults(toolStart{Outcome: compaction.Outcome{Sequence: seq}}, map[string][]compaction.Outcome{id: {o}})
		}
		if first {
			wait(4, "b", create)
		}
		wait(5, "a", remove)
		wait(6, "b", create)
		wait(7, "a", remove) // repeated notification
		edits := compaction.ExtractFacts(nil, h.handoff()...).Changed
		require.Equal(t, []compaction.FileChange{{Path: "same", Added: 1, Removed: 1}}, edits)
		// The child's own evidence still records its actual operation.
		assert.True(t, create.Edits[0].Created)
		assert.True(t, remove.Edits[0].Deleted)
	}
}

func TestToolFacts_MissingSkillIdentity(t *testing.T) {
	t.Parallel()
	for _, body := range []string{"", "name: guessed", "---\nname: open", "---\nname: x\nname: y\n---", "---\nname: \n---"} {
		opState, err := json.Marshal(operation.SkillUseState{Path: "/example/alpha/SKILL.md", Content: []byte(body)})
		require.NoError(t, err)
		h := newToolHistory()
		h.completed(toolStart{}, operation.Operation{ID: "op", Status: operation.StatusCompleted, Type: operation.TypeSkillUse, Version: operation.VersionSkillUse, State: opState})
		assert.Empty(t, h.events)
	}
}

func TestToolFacts_ViewImageAlias(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		workspace, request, actual string
		alias                      bool
	}{
		{"/work", "a.png", "/work/b.png", false},
		{"/work", "a.png", "/other/a.png", false},
		{"", "a.png", "/work/a.png", false},
		{"/work", "a.png", "/work/a.png", true},
		{"/work", "symlink/../a.png", "/work/a.png", false},
		{"/work", "symlink/../a.png", "/work/symlink/../a.png", true},
		{"/work", "/other/a.png", "/other/a.png", true},
	} {
		h := newToolHistory()
		h.workspace = tc.workspace
		call := llm.Item{Type: llm.ItemToolCall, Data: llm.ToolCall{CallID: "i", Name: tool.ViewImageName, Arguments: `{"path":"` + tc.request + `"}`}}
		h.record("s", sessionstore.Item{Sequence: 1, Data: sessionstore.ModelResponse{TurnID: "t", Response: llm.Response{Output: []llm.Item{call}}}})
		op := operation.Operation{ID: "image", Type: operation.TypeViewImage, Version: operation.VersionViewImage, Status: operation.StatusCompleted, State: []byte(`{"Path":"` + tc.actual + `","Config":{"MaxSize":1,"MaxWidth":1,"MaxHeight":1},"Result":{}}`)}
		h.status(sessionstore.ToolCallStatus{TurnID: "t", CallID: "i", Status: tool.CallStatus{WaitingFor: []operation.ID{op.ID}}, Operations: []operation.Operation{op}}, 2)
		require.Len(t, h.events, 1)
		facts := compaction.ExtractFacts([]llm.Item{call}, h.events[0].Outcome)
		require.Equal(t, []string{tc.actual}, facts.Read)
		if tc.alias {
			require.Empty(t, facts.Mentioned)
		} else {
			require.Equal(t, []string{tc.request}, facts.Mentioned)
		}
	}
}

func TestToolFacts_TruncatedSuccessfulResume(t *testing.T) {
	t.Parallel()
	h := newToolHistory()
	start := toolStart{Outcome: compaction.Outcome{CallID: "resume", JobID: "child-resume"}}
	st := operation.RemoteJobState{
		Plan:           operation.RemoteJobPlan{Type: agentPlanType, Version: agentPlanVersion, Data: []byte(`{"tool":"resume_agent","arguments":{"id":" child "},"call_id":"resume"}`)},
		TerminalResult: `{"status":"large`, ResultTruncated: true,
	}
	h.agentResult(toolStart{Outcome: compaction.Outcome{CallID: "wrong"}}, st)
	require.Empty(t, h.events)
	h.agentResult(start, st)
	require.Len(t, h.events, 1)
	resume := h.events[0].Outcome
	require.Equal(t, []string{"child"}, compaction.ExtractFacts(nil, resume).Agents)
	spawn := compaction.Outcome{CallID: "spawn", JobID: "child-start", AgentID: "child", Nickname: "scribe"}
	closeJob := compaction.Outcome{CallID: "close", JobID: "child-close", Closed: "child"}
	got := compaction.ExtractFacts(nil, spawn, closeJob, resume, resume)
	require.Equal(t, []string{"child (scribe)"}, got.Agents)
	require.Empty(t, compaction.ExtractFacts(nil, resume, closeJob).Agents)
}
