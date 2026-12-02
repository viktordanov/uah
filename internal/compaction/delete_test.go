package compaction_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/harness/llm"

	"github.com/viktordanov/uah/internal/compaction"
)

func reasoning(id string) llm.Item {
	return llm.Item{ProviderID: id, Type: llm.ItemReasoning, Data: llm.Reasoning{Raw: []byte(`{"type":"reasoning","id":"` + id + `","encrypted_content":"x"}`)}}
}

// labels names each item: reasoning by its ID, the rest as texts does.
func labels(items []llm.Item) []string {
	var out []string
	for _, it := range items {
		if _, ok := it.Data.(llm.Reasoning); ok {
			out = append(out, "reasoning "+it.ProviderID)

			continue
		}
		out = append(out, texts([]llm.Item{it})...)
	}

	return out
}

// responses is a turn of four model responses: a call alone, a message
// and a call, two calls, and a call, each after its reasoning.
func responses() []llm.Item {
	return []llm.Item{
		msg(llm.RoleSystem, "sys"),
		msg(llm.RoleUser, "go"),
		reasoning("r1"), call("c1"), result("c1", "one"),
		reasoning("r2"), msg(llm.RoleAssistant, "next"), call("c2"), result("c2", "two"),
		reasoning("r3"), call("c3a"), call("c3b"), result("c3a", "three a"), result("c3b", "three b"),
		reasoning("r4"), call("c4"), result("c4", "four"),
		msg(llm.RoleAssistant, "done"),
	}
}

// TestDelete_LeavesOutPairsAndTheirOnlyReasoning: a deleted call goes with
// its output; its response's reasoning goes only when nothing else of that
// response stays, so no reasoning item is left without the item it led to.
func TestDelete_LeavesOutPairsAndTheirOnlyReasoning(t *testing.T) {
	items := responses()
	out := compaction.Delete(items, []string{"c1", "c2", "c3a"})

	assert.Equal(t, []string{
		"system: sys", "user: go",
		"reasoning r2", "assistant: next",
		"reasoning r3", "call c3b", "result c3b",
		"reasoning r4", "call c4", "result c4",
		"assistant: done",
	}, labels(out))
	assert.Len(t, items, 18, "items is not changed")
	assert.Equal(t, items, compaction.Delete(items, nil))
}

// TestApply_DeletedCallsStayPrefixStable: the rewrite of a longer history
// starts with the rewrite of a shorter one, so the prompt cache holds
// between the requests after a delete pass.
func TestApply_DeletedCallsStayPrefixStable(t *testing.T) {
	items := responses()
	rec := compaction.Record{}.WithHidden([]string{"c1", "c3a"}, compaction.ShapeDelete)
	require.Equal(t, []string{"c1", "c3a"}, rec.Deleted)
	require.Empty(t, rec.Elided)
	full, err := compaction.Apply(items, rec)
	require.NoError(t, err)
	for _, end := range []int{5, 9, 14, 17} { // after each call's output
		part, err := compaction.Apply(items[:end], rec)
		require.NoError(t, err)
		assert.Equal(t, part, full[:len(part)], "a request that ends after item %d", end)
	}
}

func TestElision_ShapeFor(t *testing.T) {
	assert.Equal(t, compaction.ShapeStub, compaction.Elision{}.ShapeFor("gpt-6.2-astra"), "the default stays the stub, on every model")
	assert.Equal(t, compaction.ShapeDelete, compaction.Elision{Shape: compaction.ShapeDelete}.ShapeFor("gpt-6-astra"))
	auto := compaction.Elision{Shape: compaction.ShapeAuto}
	for model, want := range map[string]compaction.ElideShape{
		"gpt-6.2-astra":        compaction.ShapeDelete,
		"gpt-6.3":              compaction.ShapeDelete,
		"gpt-6.10-mini":        compaction.ShapeDelete,
		"gpt-7":                compaction.ShapeDelete,
		"openai/gpt-6.2-astra": compaction.ShapeDelete,
		"GPT-6.2":              compaction.ShapeDelete,
		"gpt-6-astra":          compaction.ShapeStub,
		"gpt-6.1":              compaction.ShapeStub,
		"gpt-5.6":              compaction.ShapeStub,
		"gpt-oss-120b":         compaction.ShapeStub,
		"claude-opus-5-5":      compaction.ShapeStub,
		"":                     compaction.ShapeStub,
	} {
		assert.Equal(t, want, auto.ShapeFor(model), model)
		assert.Equal(t, want == compaction.ShapeStub, compaction.EditsInPlaceSafe(model), model)
	}
}

// TestAutomatic_ElidesInTheConfiguredShape: the elision pass deletes whole
// calls in ShapeDelete and stubs them otherwise; a summary after it keeps
// the deleted calls still after what it covers.
func TestAutomatic_ElidesInTheConfiguredShape(t *testing.T) {
	ctx := context.Background()
	input := append([]llm.Item{msg(llm.RoleSystem, "sys"), msg(llm.RoleUser, "go")}, calls(14, func(int) int { return 500 })...)
	input = append(input, msg(llm.RoleUser, "more"))
	req := compaction.Request{Input: input, Trigger: compaction.TriggerAuto, Start: time.Now()}
	env := compaction.Env{Window: 100_000, Limit: 50_000, Model: "gpt-6.2-astra", Settings: compaction.Settings{Elision: compaction.DefaultElision}}

	stubbed, err := compaction.Automatic{}.Compact(ctx, req, env)
	require.NoError(t, err)
	assert.Equal(t, []string{"c0", "c1", "c2", "c3"}, stubbed.Elided, "the default stubs, on gpt-6.2-astra too")
	assert.Empty(t, stubbed.Deleted)

	env.Settings.Elision.Shape = compaction.ShapeAuto
	deleted, err := compaction.Automatic{}.Compact(ctx, req, env)
	require.NoError(t, err)
	assert.Empty(t, deleted.Elided)
	assert.Equal(t, stubbed.Elided, deleted.Deleted)
	assert.Equal(t, compaction.StrategyElide, deleted.Stats.Strategy)
	assert.Equal(t, 4, deleted.Stats.Elided)
	view, err := compaction.Apply(input, deleted)
	require.NoError(t, err)
	assert.Equal(t, []string{"system: sys", "user: go"}, labels(view[:2]))
	assert.Equal(t, []string{"call c4", "result c4"}, labels(view[2:4]), "c0 to c3 are gone whole")
	assert.Len(t, view, 2+2*10+1)
	assert.Less(t, deleted.Stats.After, stubbed.Stats.After)

	// A summary later covers every deleted call and keeps the last two.
	next := append(input, bash("c99", "ls", "a")...)
	req = compaction.Request{Input: next, Latest: &deleted, Trigger: compaction.TriggerManual, Start: time.Now()}
	env.Settings.KeepCalls = 2
	env.Summarize = func(_ context.Context, view []llm.Item) (compaction.Summary, error) {
		assert.NotContains(t, labels(view), "call c3", "the summary reads the view, without the deleted calls")

		return compaction.Summary{Text: "summary"}, nil
	}
	summary, err := compaction.Automatic{}.Compact(ctx, req, env)
	require.NoError(t, err)
	assert.Empty(t, summary.Deleted, "every deleted call is covered now")
}

func TestLog_ReadsADeletePass(t *testing.T) {
	log := compaction.OpenLog(t.TempDir(), "s1")
	rec := compaction.Record{Deleted: []string{"c1"}, Trigger: compaction.TriggerAuto, At: time.Unix(1, 0).UTC()}
	require.NoError(t, log.Append(rec))
	got, _, err := log.Last()
	require.NoError(t, err)
	assert.Equal(t, &rec, got)
}
