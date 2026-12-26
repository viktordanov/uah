package embedded

import (
	"encoding/json/v2"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/harness/contextbuilder"
	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah-core/harness/sessionstore"
	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/compaction"
)

func TestProgressBuilderLegacyDeadline(t *testing.T) {
	t.Parallel()

	call := llm.Item{Type: llm.ItemToolCall, Data: llm.ToolCall{CallID: "cli", Name: "Bash"}}
	waiting := compaction.MarkProgress(factResult("cli", contextbuilder.ToolCallRunningPayload))
	done := factResult("cli", progressPayload)
	input := []llm.Item{{}, call, waiting, {Type: llm.ItemMessage, Data: llm.Message{Role: llm.RoleUser, Text: "steer"}},
		{Type: llm.ItemMessage, Data: llm.Message{Role: llm.RoleAssistant, Text: "waiting"}}}
	live := append(input, compaction.MarkProgress(done))
	rec, err := compaction.NewClear(live, time.Now())
	require.NoError(t, err)
	rec.MarkedProgress = false
	rec.ClearedResults = newToolHistory().clearedDesktopCalls(live[1:], true)
	require.Equal(t, []string{"cli"}, rec.ClearedResults)
	// The bytes are identical, but the result in the deadline's slot
	// now completes the old call. The saved pending count is unsafe.
	replay := append(input, done, call, factResult("cli", "fresh"))
	hash, err := compaction.Hash(replay[1 : 1+rec.Covered])
	require.NoError(t, err)
	require.Equal(t, rec.Hash, hash)
	client := &recordingClient{}
	sw, err := newSwitcher("m", variant{}, 1, func(variant) (Client, error) { return client, nil })
	require.NoError(t, err)
	c := compactor{ctx: t.Context(), next: sw, record: &rec, emit: func(core.Event) {}}
	_, err = c.Respond(t.Context(), llm.Request{Input: replay}, llm.RequestOptions{})
	require.ErrorContains(t, err, "/clear")
	require.Empty(t, client.reqs)
}

func TestProgressBuilderPreservesOverlappingResultTypes(t *testing.T) {
	t.Parallel()

	b := &progressBuilder{Builder: contextbuilder.NewBuilder()}
	b.AddModelResponse(llm.Response{Output: []llm.Item{
		{Type: llm.ItemToolCall, Data: llm.ToolCall{CallID: "id", Name: "Bash"}},
		{Type: llm.ItemToolCall, Data: llm.ToolCall{CallID: "id", Name: toolSearchName, Search: true}},
	}})
	answer := factResult("id", "the answer").Data.(llm.ToolResult)
	answer.CallType = llm.ToolFunction
	contextbuilder.AddResult(b, answer, false)
	contextbuilder.AddResult(b, llm.ToolResult{CallID: "id", CallType: llm.ToolSearch}, false)
	built, err := b.Build()
	require.NoError(t, err)
	eager := llm.InputForTools(built.Request.Input, nil)
	require.Len(t, eager, 3)
	require.Equal(t, answer, eager[2].Data)
}

func TestProgressBuilderLegacyOverlap(t *testing.T) {
	t.Parallel()

	build := func(b contextbuilder.Builder, text string) []llm.Item {
		t.Helper()
		b.AddModelResponse(response("one", "cli").Data.(sessionstore.ModelResponse).Response)
		b.AddToolResult("cli", nil, true)
		b.Commit()
		b.AddModelResponse(response("two", "cli").Data.(sessionstore.ModelResponse).Response)
		for _, value := range []string{text, "cleared-private"} {
			b.AddToolResult("cli", []llm.ToolResultOutput{{Kind: llm.ToolResultText, Value: value}}, false)
		}
		b.Commit()
		built, err := b.Build()
		require.NoError(t, err)

		return built.Request.Input
	}
	for _, text := range []string{contextbuilder.ToolCallRunningPayload, "ordinary"} {
		old := build(contextbuilder.NewBuilder(), text)
		rec, err := compaction.NewRecordCovering(old, len(old)-1, "", compaction.TriggerClear, "", time.Now())
		require.NoError(t, err)
		rec.Floor = rec.Covered
		replayed := build(&progressBuilder{Builder: contextbuilder.NewBuilder()}, text)
		c := compactor{record: &rec}
		view := c.apply(replayed)
		if text == "ordinary" {
			require.NoError(t, c.clearErr)
			require.Equal(t, replayed[:1], view)

			continue
		}
		require.Len(t, replayed, len(old)+1)
		require.Empty(t, view)
		require.ErrorContains(t, c.clearErr, "/clear")
	}
}

func TestProgressBuilder(t *testing.T) {
	t.Parallel()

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

// TestProgressBuilderKeepsResultOrigin: the engine's builder passes a
// translated result's stamp on, so the user's answer reaches the reviewer
// as theirs.
func TestProgressBuilderKeepsResultOrigin(t *testing.T) {
	t.Parallel()

	b := &progressBuilder{Builder: contextbuilder.NewBuilder()}
	b.AddModelResponse(llm.Response{Output: []llm.Item{{Type: llm.ItemToolCall, Data: llm.ToolCall{CallID: "q", Name: "request_user_input"}}}})
	contextbuilder.AddResult(b, llm.ToolResult{CallID: "q", Output: []llm.ToolResultOutput{{Kind: llm.ToolResultText, Value: "{}"}}, Origin: "user-answer:00"}, false)
	built, err := b.Build()
	require.NoError(t, err)
	i := slices.IndexFunc(built.Request.Input, func(item llm.Item) bool { return item.Type == llm.ItemToolResult })
	require.GreaterOrEqual(t, i, 0)
	require.Equal(t, "user-answer:00", built.Request.Input[i].Data.(llm.ToolResult).Origin)
}
