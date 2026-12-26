package embedded

import (
	"encoding/json/v2"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/harness/inbox"
	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah-core/harness/operation"
	"github.com/viktordanov/uah-core/harness/session"
	"github.com/viktordanov/uah-core/harness/sessionstore"
	"github.com/viktordanov/uah-core/harness/tool"

	"github.com/viktordanov/uah/internal/contextprep"
)

type resultRenderer string

func (resultRenderer) Translate(tool.Context, llm.ToolCall) tool.CallStatus {
	panic("checkpoint replay attempted to run a tool")
}

func (r resultRenderer) TranslateResult(id string, _ tool.CallStatus, _ []operation.Operation) (llm.ToolResult, error) {
	return llm.ToolResult{CallID: id, Output: []llm.ToolResultOutput{{Kind: llm.ToolResultText, Value: string(r)}}}, nil
}

func TestCheckpointRendersActiveOutputWithCurrentTool(t *testing.T) {
	t.Parallel()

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
	t.Parallel()

	input := func(seq int, text string) sessionstore.Item {
		t.Helper()
		payload, err := json.Marshal(text)
		require.NoError(t, err)

		return sessionstore.Item{Sequence: sessionstore.Sequence(seq), Kind: sessionstore.ItemInput, Data: inbox.Input{Kind: inbox.InputExternal, ID: inbox.ID(strconv.Itoa(seq)), Payload: payload}}
	}
	baseline := input(1, contextprep.Open+"\nstart")
	in := baseline.Data.(inbox.Input)
	in.Kind = inbox.InputDeveloper
	in.ID = preparedID + "start:root:sandbox:instructions"
	baseline.Data = in
	const large = "big/x.go "
	prefix := []sessionstore.Item{baseline, input(2, "tiny/one"), input(3, "small/two"), input(4, large+strings.Repeat("x", replayTaskBytes-len(large)))}
	recent, err := indexTasks(prefix)
	require.NoError(t, err)
	saved := resumeData{Recent: recent}
	saved.keepMetadata(prefix, nil)
	check := func(tail []sessionstore.Item, want []string) {
		t.Helper()
		plain := replayPrepared(slices.Concat(prefix, tail), nil)
		restored := replayWithClear(slices.Concat(saved.Metadata, tail), nil, nil, nil, recent)
		require.Equal(t, want, plain.paths)
		require.Equal(t, plain.paths, restored.paths)
	}
	check(nil, []string{"big/x.go"})
	// The tail displaces the large task, leaving space for both older paths.
	tail := []sessionstore.Item{input(5, "new/read.go")}
	check(tail, []string{"new/read.go", "small/two", "tiny/one"})
	for len(tail) < len(discoveryTasks{}.indices) {
		tail = append(tail, input(5+len(tail), "continue"))
	}
	check(tail, []string{"new/read.go"})
}

func TestCheckpointTaskIndexBounds(t *testing.T) {
	t.Parallel()

	var words []string
	for i := range 32 {
		words = append(words, strconv.Itoa(i)+"/"+strings.Repeat("a", 512))
	}
	payload, err := json.Marshal(strings.Join(words, " "))
	require.NoError(t, err)
	items := make([]sessionstore.Item, len(discoveryTasks{}.indices))
	for i := range items {
		items[i] = sessionstore.Item{Sequence: sessionstore.Sequence(1 + i), Kind: sessionstore.ItemInput, Data: inbox.Input{Kind: inbox.InputExternal, ID: inbox.ID(strconv.Itoa(i)), Payload: payload}}
	}
	index, err := indexTasks(items)
	require.ErrorContains(t, err, "discovery budget")
	require.Nil(t, index)
}

func TestCheckpointForkPreservesContextInputs(t *testing.T) {
	t.Parallel()
	input := func(kind inbox.InputKind, id string) sessionstore.Item {
		return sessionstore.Item{Kind: sessionstore.ItemInput, Data: inbox.Input{Kind: kind, ID: inbox.ID(id)}}
	}
	off := input(inbox.InputControl, discoveryOff+"first")
	on := input(inbox.InputControl, discoveryOn+"second")
	archive := input(inbox.InputControl, projectArchivePrefix+"display.checksum")
	task := input(inbox.InputExternal, "task")
	report := input(inbox.InputExternal, "uah-report-24ac8b9b-1769-49d5-b5d0-38413385137d")
	updated := input(inbox.InputDeveloper, "snapshot")
	for _, items := range [][]sessionstore.Item{{task}, {updated}, {on, archive}, {off, on}, {off, report}, {off, on, task, off}} {
		require.False(t, canProjectHistory(items, items[:len(items)-1]))
		require.True(t, canProjectHistory(items, items))
	}
	require.True(t, canProjectHistory([]sessionstore.Item{off, task}, []sessionstore.Item{off}))
}
