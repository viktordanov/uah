package compaction_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/harness/llm"

	"github.com/viktordanov/uah/internal/compaction"
)

func TestPinned_KeepsEveryMessageUnderTheCap(t *testing.T) {
	covered := []llm.Item{msg(llm.RoleUser, "first"), call("a"), result("a", "x"), msg(llm.RoleUser, "second")}
	assert.Equal(t, []string{"user: first", "user: second"}, texts(compaction.Pinned(covered, 100)))
}

// TestPinned_ProtectsTheOldest: over the cap, the oldest messages fill
// half of it and the newest the rest, whole; the middle is left out with
// a note, where Kept would have dropped the oldest.
func TestPinned_ProtectsTheOldest(t *testing.T) {
	var covered []llm.Item
	for i := range 10 {
		covered = append(covered, msg(llm.RoleUser, fmt.Sprintf("%d%s", i, strings.Repeat("m", 39))), msg(llm.RoleAssistant, "ok")) // 10 tokens each
	}
	pinned := compaction.Pinned(covered, 40)
	got := texts(pinned)
	require.Len(t, got, 5)
	assert.Equal(t, compaction.Origin, pinned[2].Data.(llm.Message).Origin, "the note is uah's")
	assert.Empty(t, pinned[1].Data.(llm.Message).Origin, "a kept message stays the user's")
	assert.True(t, strings.HasPrefix(got[0], "user: 0m"))
	assert.True(t, strings.HasPrefix(got[1], "user: 1m"))
	assert.Equal(t, "user: [uah left out 6 of the user's messages here, about 60 tokens, to fit; the summary log covers them.]", got[2])
	assert.True(t, strings.HasPrefix(got[3], "user: 8m"))
	assert.True(t, strings.HasPrefix(got[4], "user: 9m"))
	for _, s := range got {
		assert.NotContains(t, s, "truncated", "no message is cut")
	}
}

func TestPinned_CutsOnlyAFirstMessageOverItsShare(t *testing.T) {
	covered := []llm.Item{msg(llm.RoleUser, strings.Repeat("f", 400)), msg(llm.RoleUser, "b"), msg(llm.RoleUser, "last")}
	got := texts(compaction.Pinned(covered, 40))
	require.Len(t, got, 3)
	assert.Contains(t, got[0], "tokens truncated", "the first message alone is over half the cap")
	assert.Equal(t, []string{"user: b", "user: last"}, got[1:])
}

func TestAttempts_FoldsRetries(t *testing.T) {
	items := history(
		bash("1", "go test ./x", "--- FAIL\nExit code: 1"),
		bash("2", "make lint", "Stderr:\nlint: bad\nExit code: 2"),
		bash("3", "go test ./x", "FAIL: TestA\nExit code: 1"),
		bash("4", "go test ./x", "ok"),
		bash("5", "ls", "a b"),
		applyPatch("6", "*** Begin Patch\n*** Update File: a.go\n@@\n-x\n+y\n*** End Patch", "error: context not found"),
	)
	got := compaction.Attempts(items)
	require.Len(t, got, 3, "a command that never failed is no attempt")
	assert.Equal(t, compaction.Attempt{Command: "make lint", Runs: 1, Failed: 1, Exit: 2, Outcome: "lint: bad"}, got[0])
	assert.Equal(t, compaction.Attempt{Command: "go test ./x", Runs: 3, Failed: 2, Exit: 1, Outcome: "FAIL: TestA", Passed: true}, got[1])
	assert.Equal(t, compaction.Attempt{Command: "apply_patch a.go", Runs: 1, Failed: 1, Exit: -1, Outcome: "error: context not found"}, got[2])

	state := compaction.HybridState(items, "", compaction.ReloadSkillsTokens, nil)
	assert.Contains(t, state, "`go test ./x` exit 1 (3 runs, 2 failed, passed later): FAIL: TestA")
	assert.Contains(t, state, "`apply_patch a.go` did not apply: error: context not found")
}

// recorder is a summary call that answers each view with a numbered
// summary of size bytes, and keeps the views.
type recorder struct {
	views [][]llm.Item
	size  int
}

func (r *recorder) summarize(_ context.Context, view []llm.Item) (compaction.Summary, error) {
	r.views = append(r.views, view)
	text := fmt.Sprintf("summary %d", len(r.views))

	return compaction.Summary{Text: text + strings.Repeat(".", max(r.size-len(text), 0))}, nil
}

// turn is a user message, then a Bash call and its output.
func turn(n int, output string) []llm.Item {
	id := fmt.Sprintf("c%d", n)

	return append([]llm.Item{msg(llm.RoleUser, fmt.Sprintf("do step %d", n))}, bash(id, fmt.Sprintf("run %d", n), output)...)
}

func hybridEnv(r *recorder) compaction.Env {
	return compaction.Env{Window: 1_000_000, Limit: 900_000, Summarize: r.summarize}
}

// TestHybrid_SummarizesOnlyTheNewStretch: each compaction summarizes the
// raw items since the last one, never a summary, and appends to the log;
// the first user message stays word for word, and the last calls stay.
func TestHybrid_SummarizesOnlyTheNewStretch(t *testing.T) {
	r := &recorder{}
	h := compaction.Hybrid{KeepCalls: 1}
	hist := history([]llm.Item{msg(llm.RoleSystem, "sys")}, turn(1, "Exit code: 1"), turn(2, "ok"), turn(3, "ok"))
	first, err := h.Compact(context.Background(), compaction.Request{Input: hist, Trigger: compaction.TriggerAuto, Start: time.Now()}, hybridEnv(r))
	require.NoError(t, err)
	require.Len(t, first.Log, 1)
	assert.Equal(t, compaction.LogEntry{From: 0, To: 7, Text: "summary 1"}, first.Log[0], "the last call and its output stay")
	assert.Equal(t, compaction.StrategyHybrid, first.Stats.Strategy)

	hist = append(hist, history(turn(4, "ok"), turn(5, "ok"))...)
	second, err := h.Compact(context.Background(), compaction.Request{Input: hist, Latest: &first, Trigger: compaction.TriggerAuto, Start: time.Now()}, hybridEnv(r))
	require.NoError(t, err)
	require.Len(t, r.views, 2)
	assert.Equal(t, []string{"system: sys", "call c3", "result c3", "user: do step 4", "call c4", "result c4", "user: do step 5"}, texts(r.views[1]),
		"the second call reads the raw stretch after the first, with no summary in it")
	assert.Equal(t, []compaction.LogEntry{{From: 0, To: 7, Text: "summary 1"}, {From: 7, To: 13, Text: "summary 2"}}, second.Log)

	view, err := compaction.Apply(hist, second)
	require.NoError(t, err)
	out := texts(view)
	assert.Equal(t, []string{"system: sys", "user: do step 1", "user: do step 2", "user: do step 3", "user: do step 4", "user: do step 5"}, out[:6], "the user's words are pinned, oldest first")
	assert.Contains(t, out[6], `<summary_part n="1" of="2" when="earlier">`)
	assert.Contains(t, out[6], "summary 2")
	assert.Contains(t, out[6], "`run 1` exit 1", "the state reads every raw covered item, the first stretch's too")
	assert.Equal(t, []string{"call c5", "result c5"}, out[7:], "the last call stays verbatim")
}

// TestHybrid_MergesTheOldestEntriesFromTheirRawItems: past the log's cap,
// the older half is summarized again from its raw items, long outputs as
// stubs, never from the summaries.
func TestHybrid_MergesTheOldestEntriesFromTheirRawItems(t *testing.T) {
	r := &recorder{size: 400}                            // 100 tokens a summary
	h := compaction.Hybrid{KeepCalls: 1, LogTokens: 350} // two entries fit, three do not
	long := strings.Repeat("o", 2000)
	hist := []llm.Item{msg(llm.RoleSystem, "sys")}
	var rec *compaction.Record
	for n := 1; n <= 4; n++ {
		hist = append(hist, history(turn(2*n-1, long), turn(2*n, "ok"))...)
		next, err := h.Compact(context.Background(), compaction.Request{Input: hist, Latest: rec, Trigger: compaction.TriggerAuto, Start: time.Now()}, hybridEnv(r))
		require.NoError(t, err)
		rec = &next
	}
	require.Len(t, r.views, 6, "four stretches, and a merge in rounds 3 and 4")
	merge := texts(r.views[3])
	assert.Equal(t, "system: sys", merge[0])
	assert.Equal(t, "user: do step 1", merge[1], "the merge reads the raw items from the start")
	for _, v := range append(r.views[3], r.views[5]...) {
		if m, ok := v.Data.(llm.Message); ok {
			assert.NotContains(t, m.Text, "summary ", "a merge reads no summary")
		}
		if res, ok := v.Data.(llm.ToolResult); ok {
			assert.NotContains(t, compaction.ResultText(res), long, "a long output is a stub in a merge")
		}
	}
	require.Len(t, rec.Log, 2)
	assert.Equal(t, 0, rec.Log[0].From)
	assert.Equal(t, rec.Log[0].To, rec.Log[1].From, "the log covers the raw history with no gap")
	assert.Equal(t, "summary 6", rec.Log[0].Text[:9], "the merge of the oldest entries")
	assert.Equal(t, "summary 5", rec.Log[1].Text[:9], "the latest stretch")
}

func TestHybrid_AnotherStrategysRecordStartsTheLogOver(t *testing.T) {
	r := &recorder{}
	hist := history([]llm.Item{msg(llm.RoleSystem, "sys")}, turn(1, "ok"), turn(2, "ok"), turn(3, "ok"))
	prev, err := compaction.NewRecordCovering(hist, 3, "an older summary", compaction.TriggerAuto, "m", time.Now())
	require.NoError(t, err)
	rec, err := compaction.Hybrid{KeepCalls: 1}.Compact(context.Background(), compaction.Request{Input: hist, Latest: &prev, Trigger: compaction.TriggerAuto, Start: time.Now()}, hybridEnv(r))
	require.NoError(t, err)
	assert.Equal(t, []compaction.LogEntry{{From: 0, To: 7, Text: "summary 1"}}, rec.Log)
	assert.NotContains(t, rec.Summary, "an older summary")
}
