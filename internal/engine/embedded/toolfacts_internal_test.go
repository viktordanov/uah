package embedded

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/harness/contextbuilder"
	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah-core/harness/operation"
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
	h.events = []toolEvent{{toolStart: anchored(marker{id: "c", n: 2}, compaction.Outcome{CallID: "c", JobID: "new", Command: "build", Directory: "/work", Exit: new(2)})}}
	items := []llm.Item{{}, call, factResult("c", "first"), call, factResult("c", contextbuilder.ToolCallRunningPayload)}
	assert.Empty(t, h.receipts(items), "the first call or a pending marker cannot anchor the second result")
	items = append(items, factResult("c", "Still running after 1 second. The call continues in the background, and its result arrives in a later turn."))
	assert.Empty(t, h.receipts(items))
	got := h.receipts(append(items, factResult("c", "final")))
	require.Len(t, got, 1)
	assert.Equal(t, 3, got[0].Call)
	assert.Equal(t, 6, got[0].Result)
}

func TestToolFacts_OnlyInjectedNotificationsCountOnce(t *testing.T) {
	h := newToolHistory()
	launch := anchored(marker{id: "start", n: 1}, compaction.Outcome{CallID: "start", JobID: "launch", Directory: "/work", Command: "build", Started: 1})
	h.launches[shellKey{"shell-1", "/log"}] = launch
	end := engine.ShellEnd{ID: "shell-1", Log: "/log", Command: "build", State: engine.ShellExited, ExitCode: new(3)}
	text, err := engine.ShellNotification(end)
	require.NoError(t, err)
	note := llm.Item{Type: llm.ItemMessage, Data: llm.Message{Role: llm.RoleUser, Text: text}}
	items := []llm.Item{{}, {Type: llm.ItemToolCall, Data: llm.ToolCall{CallID: "start", Name: "Bash"}}, factResult("start", "started"), note}
	pasted := input(t, "user", text)
	pasted.Sequence = 3
	h.record("s", pasted)
	assert.Empty(t, h.receipts(items))
	injected := input(t, uahsession.InjectedIDPrefix+"a", text)
	injected.Sequence = 4
	h.record("s", injected)
	assert.Empty(t, h.receipts(items), "the identical pasted text was earlier")
	items = append(items, note)
	got := h.receipts(items)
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
	for _, test := range []string{"same batch", "inherited", "two waits", "unrelated parent failure"} {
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
			case "same batch":
				add(8, failure, linked[0])
			case "two waits":
				add(7, failure)
				add(8, linked...)
			}
			add(10, linked...) // a duplicate notification
			outcomes := h.handoff()
			if test == "unrelated parent failure" {
				require.Len(t, outcomes, 1)
				assert.Equal(t, "other", outcomes[0].JobID)
			} else {
				assert.Empty(t, outcomes)
			}
		})
	}
}
