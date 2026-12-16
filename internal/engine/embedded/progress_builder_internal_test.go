package embedded

import (
	"encoding/json/v2"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/harness/contextbuilder"
	"github.com/viktordanov/uah-core/harness/llm"

	"github.com/viktordanov/uah/internal/compaction"
)

func TestProgressBuilder(t *testing.T) {
	b := &progressBuilder{Builder: contextbuilder.NewBuilder()}
	output := func(value string) []llm.ToolResultOutput {
		return []llm.ToolResultOutput{{Kind: llm.ToolResultText, Value: value}}
	}
	// A terminal result matching core's placeholder must survive a new
	// staged result for the same ID. Only the real placeholder goes away.
	b.AddToolResult("same", output(contextbuilder.ToolCallRunningPayload), false)
	b.AddToolResult("same", nil, true)
	b.progress(nil)
	b.AddToolResult("same", output(progressPayload), false)
	b.AddToolResult("same", output(progressPayload), false)
	b.AddToolResult("other", nil, true)
	b.Commit()
	built, err := b.Build()
	require.NoError(t, err)
	req := built.Request
	plain := []llm.Item{
		req.Input[0], factResult("same", contextbuilder.ToolCallRunningPayload),
		factResult("same", progressPayload), factResult("same", progressPayload),
		factResult("other", contextbuilder.ToolCallRunningPayload),
	}
	require.Equal(t, plain, compaction.WithoutProgressMarks(req.Input))
	for _, hash := range []func([]llm.Item) (string, error){compaction.Hash, compaction.Shape} {
		old, err := hash(plain)
		require.NoError(t, err)
		got, err := hash(req.Input)
		require.NoError(t, err)
		require.Equal(t, old, got)
	}
	wire, err := json.Marshal(req.Input[1:])
	require.NoError(t, err)
	var prefix []llm.Item
	require.NoError(t, json.Unmarshal(wire, &prefix))
	seed := &progressBuilder{Builder: contextbuilder.NewBuilder()}
	seed.AddModelResponse(llm.Response{Output: prefix})
	restored, err := seed.Build()
	require.NoError(t, err)
	require.Equal(t, req.Input, restored.Request.Input)

	client := &recordingClient{}
	sw, err := newSwitcher("m", variant{}, 1, func(variant) (Client, error) { return client, nil })
	require.NoError(t, err)
	for _, adapter := range []llm.Adapter{sw, sw.direct()} {
		_, err := adapter.Respond(t.Context(), req, llm.RequestOptions{})
		require.NoError(t, err)
	}
	require.Len(t, client.reqs, 2)
	for _, sent := range client.reqs {
		require.Equal(t, plain, sent.Input)
	}
	for i, item := range req.Input {
		require.Equal(t, i == 2 || i == 4, compaction.ClearProgress(item))
	}
}
