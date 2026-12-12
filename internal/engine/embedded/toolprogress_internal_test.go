package embedded

import (
	"encoding/json"
	"strings"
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
)

const progressPayload = "Still running after 1 second. The call continues in the background, and its result arrives in a later turn."

func shellStatus(t *testing.T, turn session.TurnID, id, out string) sessionstore.ToolCallStatus {
	t.Helper()
	state, err := json.Marshal(operation.ShellState{
		Input:  operation.ShellInput{Command: "build", Shell: "/bin/sh", Directory: "/work"},
		Result: &operation.ShellResult{Out: out, ExitCode: 2},
	})
	require.NoError(t, err)
	op := operation.Operation{
		ID: "job", Type: operation.TypeShell, Version: operation.VersionShell,
		Status: operation.StatusCompleted, State: state, MaxOutputLength: 4096,
	}

	return sessionstore.ToolCallStatus{
		TurnID: turn, CallID: id, Status: tool.CallStatus{WaitingFor: []operation.ID{op.ID}},
		Operations: []operation.Operation{op},
	}
}

func TestToolProgressPreservesLateResult(t *testing.T) {
	t.Parallel()
	builder := contextbuilder.NewBuilder()
	h := newToolHistory()
	response := func(id string) llm.Response {
		return llm.Response{Output: []llm.Item{{Type: llm.ItemToolCall, Data: llm.ToolCall{CallID: id, Name: "Bash"}}}}
	}
	result := func(id, text string) {
		builder.AddToolResult(id, []llm.ToolResultOutput{{Kind: llm.ToolResultText, Value: text}}, false)
		builder.Commit()
	}

	h.record("s", sessionstore.Item{Sequence: 1, Data: sessionstore.ModelResponse{TurnID: "start", Response: response("slow")}})
	h.record("s", sessionstore.Item{Sequence: 2, Data: sessionstore.ToolCallStatus{
		TurnID: "start", CallID: "slow", Status: tool.CallStatus{WaitingFor: []operation.ID{"job"}},
		Operations: []operation.Operation{{ID: "job", Status: operation.StatusAwaiting}},
	}})
	builder.AddModelResponse(response("slow"))
	builder.AddToolResult("slow", nil, true)
	result("slow", progressPayload+"\nOutput so far:\n"+strings.Repeat("x", 4096))
	for _, id := range []string{"ordinary", "newest"} {
		builder.AddModelResponse(response(id))
		result(id, strings.Repeat("y", 4096))
	}
	progress, err := builder.Build()
	require.NoError(t, err)
	h.record("s", sessionstore.Item{Sequence: 3, Data: session.Turn{ID: "progress"}})
	pending := h.boundary()
	require.Equal(t, []string{"slow"}, pending.outstanding())

	// A pre-compaction hook can delay the job until another request has
	// already seen the terminal result. The original request still has
	// only progress, so even an exact copy of progress in stdout is safe.
	result("slow", progressPayload)
	h.record("s", sessionstore.Item{Sequence: 4, Data: shellStatus(t, "start", "slow", progressPayload)})
	completed, err := builder.Build()
	require.NoError(t, err)
	h.record("s", sessionstore.Item{Sequence: 5, Data: session.Turn{ID: "done"}})
	assert.Empty(t, h.receipts(progress.Request.Input, pending))
	assert.Empty(t, h.boundary().outstanding())
	got := h.receipts(completed.Request.Input, h.boundary())
	require.Len(t, got, 1)
	assert.Equal(t, len(completed.Request.Input)-1, got[0].Result)
	assert.Equal(t, new(2), got[0].Exit)

	for _, shape := range []compaction.ElideShape{compaction.ShapeStub, compaction.ShapeDelete} {
		c := compactor{
			history: h, next: &switcher{model: "gpt-6.2-astra"}, window: 100_000,
			settings: compaction.Settings{Percent: 90, Elision: compaction.Elision{AfterCalls: 1, Shape: shape}},
			log:      compaction.OpenLog(t.TempDir(), "s"),
		}
		rec, err := c.compact(t.Context(), progress.Request, llm.RequestOptions{}, compactionAsk{
			trigger: compaction.TriggerAuto, boundary: pending,
		})
		require.NoError(t, err)
		assert.Equal(t, []string{"ordinary"}, rec.Hidden(), shape)
		after, err := compaction.Apply(completed.Request.Input, rec)
		require.NoError(t, err)
		assert.Contains(t, after, factResult("slow", progressPayload), shape)
	}
}
