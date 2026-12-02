package embedded

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uagent/core"
	"github.com/viktordanov/uah-core/harness/llm"

	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/engine"
)

// TestAfterAuto_StopsWhenCompactingFreedNothing: the first response after
// an automatic compaction that reports the context still near the limit
// (a report's numbers: 243.8k of a 272k window, limit 244.8k) stops
// automatic compaction for the run, once; one that left room does not.
func TestAfterAuto_StopsWhenCompactingFreedNothing(t *testing.T) {
	sw, err := newSwitcher("m", variant{}, 1, func(variant) (Client, error) { return &recordingClient{}, nil })
	require.NoError(t, err)
	newCompactor := func() *compactor {
		return &compactor{ctx: t.Context(), next: sw, window: 272_000, settings: compaction.Settings{Percent: 90}, emit: func(core.Event) {}}
	}

	c := newCompactor()
	c.measureAuto = true
	stopped := c.afterAutoLocked(243_800)
	require.NotNil(t, stopped)
	assert.Equal(t, engine.AutoCompactionStopped{At: stopped.At, Tokens: 243_800, Limit: 244_800}, *stopped)
	assert.Equal(t, maxAutoFailures, c.autoFailures, "automatic compaction stops for the run")
	assert.Contains(t, stopped.Text(), "/new")
	assert.NotContains(t, stopped.Text(), "/compact", "another compaction would not help either")
	assert.Nil(t, c.afterAutoLocked(250_000), "only the first response after the compaction counts")

	c = newCompactor()
	c.measureAuto = true
	assert.Nil(t, c.afterAutoLocked(120_000), "a compaction that left room")
	assert.Zero(t, c.autoFailures)
	assert.False(t, c.measureAuto)

	c = newCompactor()
	c.measureAuto, c.autoTail = true, 40_000
	assert.Nil(t, c.afterAutoLocked(243_800), "near the limit only with a large uncovered tail, which the next compaction covers")
	assert.Zero(t, c.autoFailures)

	c = newCompactor()
	c.measureAuto = true
	assert.Nil(t, c.afterAutoLocked(0), "a response with no usage")
	assert.False(t, c.measureAuto, "ends the check: a later one measures more than the compaction left")
	assert.Nil(t, c.afterAutoLocked(243_800))
}

// TestTailOf_OnTheCompactedView: the tail is measured at the end of the
// rewritten request, as many items as the history has after the covered,
// however few the covered became.
func TestTailOf_OnTheCompactedView(t *testing.T) {
	msg := func(role llm.Role, text string) llm.Item {
		return llm.Item{Type: llm.ItemMessage, Data: llm.Message{Role: role, Text: text}}
	}
	history := []llm.Item{msg(llm.RoleSystem, "sys")}
	for range 100 {
		history = append(history, msg(llm.RoleUser, "old"), msg(llm.RoleAssistant, "answer"))
	}
	skill := msg(llm.RoleDeveloper, "<skill>\n<name>big</name>\n"+strings.Repeat("x", 40_000)+"\n</skill>")
	history = append(history, skill, msg(llm.RoleUser, "$big now"))
	rec, err := compaction.NewRecord(history, "the summary", compaction.TriggerAuto, "m", time.Now())
	require.NoError(t, err)
	view, err := compaction.Apply(history, rec)
	require.NoError(t, err)
	require.Less(t, len(view), len(history))

	tail := tailOf(view, len(history)-1-rec.Covered)
	assert.Equal(t, compaction.EstimateTokens(history[len(history)-2:]), tail, "the skill and its message")
}

// TestPendingCount: only the pending turn's messages are left out of what a
// compaction kept; calls kept verbatim count, and a record that covers
// more than is coverable (a /clear before an unanswered message) bounds it.
func TestPendingCount(t *testing.T) {
	msg := func(role llm.Role, text string) llm.Item {
		return llm.Item{Type: llm.ItemMessage, Data: llm.Message{Role: role, Text: text}}
	}
	call := llm.Item{Type: llm.ItemToolCall, Data: llm.ToolCall{CallID: "a", Name: "Bash"}}
	result := llm.Item{Type: llm.ItemToolResult, Data: llm.ToolResult{CallID: "a", Output: []llm.ToolResultOutput{{Kind: llm.ToolResultText, Value: "out"}}}}
	input := []llm.Item{msg(llm.RoleSystem, "sys"), msg(llm.RoleUser, "first"), call, result, msg(llm.RoleAssistant, "done"),
		msg(llm.RoleDeveloper, "<skill>\n<name>s</name>\n</skill>"), msg(llm.RoleUser, "$s now")}
	assert.Equal(t, 2, pendingCount(input, 1), "keeping the last call: the call is kept, not pending")
	assert.Equal(t, 0, pendingCount(input, 6), "a clear that covers it all")
}
