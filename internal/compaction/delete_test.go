package compaction_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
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
// its output; a response whose every call is deleted goes whole, its
// message too; a response with only some calls deleted (a record from
// before Deletable) keeps its reasoning while anything else of it stays,
// so no reasoning item is left without the item it led to.
func TestDelete_LeavesOutPairsAndTheirOnlyReasoning(t *testing.T) {
	items := responses()
	out := compaction.Delete(items, []string{"c1", "c2", "c3a"})

	assert.Equal(t, []string{
		"system: sys", "user: go",
		"reasoning r3", "call c3b", "result c3b",
		"reasoning r4", "call c4", "result c4",
		"assistant: done",
	}, labels(out))
	assert.Len(t, items, 18, "items is not changed")
	assert.Equal(t, items, compaction.Delete(items, nil))
}

// atomicTurn is the response B1's live A/B saw partly deleted: a message
// and five calls, the last two with big outputs, then three one-call
// responses with small outputs.
func atomicTurn() []llm.Item {
	small, big := strings.Repeat("s", 4*50), strings.Repeat("b", 4*3_000)
	items := []llm.Item{
		msg(llm.RoleSystem, "sys"), msg(llm.RoleUser, "go"),
		reasoning("r1"), msg(llm.RoleAssistant, "reading"), call("c1"), call("c2"), call("c3"), call("c4"), call("c5"),
		result("c1", small), result("c2", small), result("c3", small), result("c4", big), result("c5", big),
	}
	for _, id := range []string{"c6", "c7", "c8"} {
		items = append(items, reasoning("r"+id), call(id), result(id, small))
	}

	return items
}

// TestDeletable_TakesWholeResponsesOnly: where the per-call rules pick the
// big outputs of a response and keep its small ones (the "message c c c X
// X" response), delete takes the whole response or none of it.
func TestDeletable_TakesWholeResponsesOnly(t *testing.T) {
	rules := compaction.DefaultElision
	view := atomicTurn()
	require.Equal(t, []string{"c4", "c5"}, rules.Elidable(view, nil), "the per-call rules pick part of the response")

	ids := rules.Deletable(view, nil)
	assert.Equal(t, []string{"c1", "c2", "c3", "c4", "c5"}, ids, "its outputs are over 2,000 tokens and three calls came after its newest")
	assert.Equal(t, ids, rules.ToHide(view, nil, compaction.ShapeDelete))
	assert.Equal(t, []string{"c4", "c5"}, rules.ToHide(view, nil, compaction.ShapeStub))
	assert.Equal(t, []string{
		"system: sys", "user: go",
		"reasoning rc6", "call c6", "result c6",
		"reasoning rc7", "call c7", "result c7",
		"reasoning rc8", "call c8", "result c8",
	}, labels(compaction.Delete(view, ids)), "the response goes whole, its reasoning and message too; the rest is unchanged")

	young := rules
	young.BigAfterCalls = 4
	assert.Empty(t, young.Deletable(view, nil), "too young: the whole response stays, though Elidable would take c4")
	assert.Equal(t, []string{"c4"}, young.Elidable(view, nil))
	assert.Empty(t, rules.Deletable(view, []string{"c4", "c5"}), "a response already hidden in part is left as it is")
	assert.Empty(t, compaction.Elision{}.Deletable(view, nil), "off")

	later := func(items []llm.Item) []llm.Item {
		for i := range 12 {
			items = append(items, bash(fmt.Sprintf("later%d", i), "ls", strings.Repeat("x", 800))...)
		}

		return items
	}
	skill := later(append(slices.Clone(view[:2]), toolCall("s", "SkillUse", map[string]any{"name": "x"}), call("k"),
		result("s", strings.Repeat("s", 40_000)), result("k", strings.Repeat("x", 40_000))))
	assert.NotContains(t, rules.Deletable(skill, nil), "k", "a response with a skill's body stays whole")
	assert.Contains(t, rules.Deletable(skill, nil), "later0")

	pending := later(append(slices.Clone(view[:9]), result("c1", strings.Repeat("x", 40_000))))
	assert.NotContains(t, rules.Deletable(pending, nil), "c1", "a response with a call still running stays")
}

// TestAutomatic_DeleteNeverChangesPartOfAResponse: after a delete pass,
// each model response of the input is in the view whole, or not at all.
func TestAutomatic_DeleteNeverChangesPartOfAResponse(t *testing.T) {
	input := append(atomicTurn(), calls(12, func(i int) int { return 100 + 300*(i%3) })...)
	input = append(input, msg(llm.RoleUser, "more"))
	env := compaction.Env{Window: 100_000, Limit: 30_000, Model: "gpt-6.2-astra", Settings: compaction.Settings{Elision: compaction.Elision{
		AfterCalls: 10, BigTokens: 2_000, BigAfterCalls: 3, Shape: compaction.ShapeDelete,
	}}}
	rec, err := compaction.Automatic{}.Compact(context.Background(), compaction.Request{Input: input, Trigger: compaction.TriggerAuto, Start: time.Now()}, env)
	require.NoError(t, err)
	require.Equal(t, compaction.StrategyElide, rec.Stats.Strategy)
	require.NotEmpty(t, rec.Deleted)
	view, err := compaction.Apply(input, rec)
	require.NoError(t, err)

	in := map[string]bool{}
	for _, item := range view {
		in[strings.Join(labels([]llm.Item{item}), "")] = true
	}
	for i := 0; i < len(input); {
		end := i + 1
		for end < len(input) && isModel(input[end]) && isModel(input[i]) {
			end++
		}
		if isModel(input[i]) {
			kept := 0
			for _, item := range input[i:end] {
				if in[strings.Join(labels([]llm.Item{item}), "")] {
					kept++
				}
			}
			assert.True(t, kept == 0 || kept == end-i, "response at %d: %d of %d items kept", i, kept, end-i)
		}
		i = end
	}
}

func isModel(item llm.Item) bool {
	switch d := item.Data.(type) {
	case llm.Message:
		return d.Role == llm.RoleAssistant
	case llm.ToolCall, llm.Reasoning:
		return true
	}

	return false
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
	// auto stubs on every model: where edits are safe a stub keeps the
	// reasoning, and on gpt-6.2 a deletion loses it as a stub does (B1).
	auto := compaction.Elision{Shape: compaction.ShapeAuto}
	for model, safe := range map[string]bool{
		"gpt-6.2-astra":        false,
		"gpt-6.3":              false,
		"gpt-6.10-mini":        false,
		"gpt-7":                false,
		"openai/gpt-6.2-astra": false,
		"GPT-6.2":              false,
		"gpt-6-astra":          true,
		"gpt-6.1-sol":          true,
		"gpt-5.6":              true,
		"gpt-oss-120b":         true,
		"claude-opus-5-5":      true,
		"":                     true,
	} {
		assert.Equal(t, compaction.ShapeStub, auto.ShapeFor(model), model)
		assert.Equal(t, safe, compaction.EditsInPlaceSafe(model), model)
	}
}

// TestAutomatic_ElidesInTheConfiguredShape: the elision pass deletes whole
// calls in ShapeDelete and stubs them otherwise, ShapeAuto included; a
// summary after it keeps the deleted calls still after what it covers.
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
	auto, err := compaction.Automatic{}.Compact(ctx, req, env)
	require.NoError(t, err)
	assert.Equal(t, stubbed.Elided, auto.Elided, "auto stubs on gpt-6.2-astra: a deletion would lose the reasoning too")
	assert.Empty(t, auto.Deleted)

	env.Settings.Elision.Shape = compaction.ShapeDelete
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

func TestApply_RestoresWholeDeletedResponsesWhenAnotherCallReusesAnID(t *testing.T) {
	t.Parallel()
	ids := []string{"c1", "c3a", "c3b", "c5"}
	rec := compaction.Record{Deleted: ids}
	original := responses()
	items := append(original, reasoning("r5"), call("c5"), call("c3a"), result("c5", "five"), result("c3a", "late"))
	got, err := compaction.Apply(items, rec)
	require.NoError(t, err)
	assert.Equal(t, compaction.Delete(items, []string{"c1"}), got, "keep both affected responses with their reasoning")
	assert.Equal(t, []string{"c1", "c3a", "c3b", "c5"}, rec.Deleted, "the saved record must remain intact")
	again, err := compaction.Apply(original, rec)
	require.NoError(t, err)
	assert.Equal(t, compaction.Delete(original, ids), again, "rewinding can make the record unambiguous again")

	// Stubs affect only individual results. Do not disturb unique ones.
	stubs, err := compaction.Apply(items, compaction.Record{Elided: ids})
	require.NoError(t, err)
	assert.Equal(t, compaction.Elide(items, []string{"c1", "c3b", "c5"}), stubs)
}

func TestSummary_RestoresElisionsWhenRetainedCallsReuseAnID(t *testing.T) {
	t.Parallel()
	input := append(responses(), msg(llm.RoleUser, "next"), reasoning("r5"), call("c5"), call("c3a"), result("c5", "five"), result("c3a", "late"))
	covered := compaction.CoverableKeeping(input, 1)
	require.Equal(t, len(responses()), covered)
	for _, prior := range []compaction.Record{
		{Deleted: []string{"c1", "c3a", "c3b"}},
		{Elided: []string{"c1", "c3a", "c3b"}},
	} {
		want, err := compaction.Apply(input, prior)
		require.NoError(t, err)
		tail := len(input) - 1 - covered
		expected := want[:len(want)-tail]
		var seen []llm.Item
		req := compaction.Request{Input: input, Latest: &prior, Trigger: compaction.TriggerManual, Start: time.Now()}
		env := compaction.Env{Window: 100000, Settings: compaction.Settings{KeepCalls: 1}}
		env.Summarize = func(_ context.Context, view []llm.Item) (compaction.Summary, error) {
			seen = view

			return compaction.Summary{Text: "summary"}, nil
		}

		rec, err := compaction.Automatic{}.Compact(t.Context(), req, env)
		require.NoError(t, err)
		assert.Equal(t, expected, seen, "the covered prefix matches the restored model view")
		assert.Empty(t, rec.Hidden(), "do not carry the old ID onto the retained call")
		assert.Equal(t, []string{"c1", "c3a", "c3b"}, prior.Hidden())
	}
}
