package embedded

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/harness/inbox"
	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah-core/harness/operation"
	"github.com/viktordanov/uah-core/harness/session"
	"github.com/viktordanov/uah-core/harness/sessionstore"
	"github.com/viktordanov/uah-core/harness/sessionstore/localfile"
	"github.com/viktordanov/uah-core/harness/tool"
)

type resultRenderer string

func (resultRenderer) Translate(tool.Context, llm.ToolCall) tool.CallStatus {
	panic("checkpoint replay attempted to run a tool")
}

func (r resultRenderer) TranslateResult(id string, _ tool.CallStatus, _ []operation.Operation) (llm.ToolResult, error) {
	return llm.ToolResult{CallID: id, Output: []llm.ToolResultOutput{{Kind: llm.ToolResultText, Value: string(r)}}}, nil
}

func TestCheckpointRendersActiveOutputWithCurrentTool(t *testing.T) {
	op := operation.Operation{ID: "op", Status: operation.StatusCompleted}
	call := llm.ToolCall{CallID: "call", Name: tool.ViewImageName, Arguments: "{}"}
	items := []sessionstore.Item{
		{Sequence: 1, Kind: sessionstore.ItemTurn, Data: session.Turn{ID: "before", Type: session.TurnRegular}},
		{Sequence: 2, Kind: sessionstore.ItemModelResponse, Data: sessionstore.ModelResponse{TurnID: "before", Response: llm.Response{Output: []llm.Item{{Type: llm.ItemToolCall, Data: call}}}}},
		{Sequence: 3, Kind: sessionstore.ItemToolCallStatus, Data: sessionstore.ToolCallStatus{TurnID: "before", CallID: call.CallID, Status: tool.CallStatus{WaitingFor: []operation.ID{op.ID}}, Operations: []operation.Operation{op}}},
		{Sequence: 4, Kind: sessionstore.ItemTurn, Data: session.Turn{ID: "current", Type: session.TurnRegular}},
	}
	registry := func(name string) tool.Registry {
		return tool.NewRegistry(tool.StaticTranslators{ViewImage: resultRenderer(name)}, tool.ViewImageName)
	}
	ctx := t.Context()
	old := replaySource{tools: registry("old")}
	seed, err := old.reconstruct(ctx, items)
	require.NoError(t, err)
	d := resumeData{Recovery: *seed}
	require.NoError(t, old.indexActive(ctx, &d, items))
	require.Equal(t, sessionstore.Sequence(2), d.Active.Start)
	require.Empty(t, d.Recovery.Input)
	restored := restoredPrefix{resumeData: d, active: items[1:]}
	require.NoError(t, restored.renderActive(ctx, registry("new")))
	require.Equal(t, "new", restored.Recovery.Input[1].Data.(llm.ToolResult).Output[0].Value)
}

func TestCheckpointRecentInputsHonorTailAndBudget(t *testing.T) {
	positions := []recentInput{{Sequence: 3, Bytes: recentInputBytes}, {Sequence: 2, Bytes: 8}, {Sequence: 1, Bytes: 4}}
	p := restoredPrefix{Checkpoint: &localfile.Checkpoint{}, resumeData: resumeData{Recent: positions}}
	require.Equal(t, []sessionstore.Sequence{3}, p.recentSelection())
	// A later tail makes the large message ineligible. Two older small
	// ones now fit in the budget and must still participate in the lookup.
	for i := range recentInputLimit {
		p.Tail = append(p.Tail, sessionstore.Item{Sequence: sessionstore.Sequence(4 + i), Kind: sessionstore.ItemInput, Data: inbox.Input{Kind: inbox.InputExternal, Payload: []byte(`"path"`)}})
		if i == 0 {
			require.Equal(t, []sessionstore.Sequence{2, 1}, p.recentSelection())
		}
	}
	require.Empty(t, p.recentSelection())
}
