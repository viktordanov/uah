package embedded

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/harness/llm"

	"github.com/viktordanov/uah/internal/compaction"
)

func TestPreparedSummaryRequiresAnExactPrefix(t *testing.T) {
	sw, err := newSwitcher("gpt-6-astra", variant{}, 1, func(variant) (Client, error) { return reasoningClient{}, nil })
	require.NoError(t, err)
	c := &compactor{next: sw, log: compaction.OpenLog(t.TempDir(), "probe"), window: 10000, settings: compaction.Settings{Percent: 90}}
	result := func(text string) llm.Item {
		return llm.Item{Type: llm.ItemToolResult, Data: llm.ToolResult{CallID: "a", Output: []llm.ToolResultOutput{{Kind: llm.ToolResultText, Value: text}}}}
	}
	input := []llm.Item{
		{Type: llm.ItemMessage, Data: llm.Message{Role: llm.RoleSystem, Text: "sys"}},
		{Type: llm.ItemToolCall, Data: llm.ToolCall{CallID: "a", Name: "Bash", Arguments: "{}"}},
		result("first"),
	}
	rec, err := compaction.NewRecord(input, "summary", compaction.TriggerAuto, "gpt-6-astra", time.Now())
	require.NoError(t, err)
	rec.Stats = &compaction.Stats{Strategy: compaction.StrategyLocal}
	hash, err := compaction.Hash(input)
	require.NoError(t, err)
	bg := &backgroundSummary{items: len(input), hash: hash, model: sw.currentModel(), record: &rec}
	changed := slices.Clone(input)
	changed[2] = result("changed")
	_, err = compaction.Apply(changed, rec)
	require.NoError(t, err, "replay intentionally permits rendered output changes")
	large := append(slices.Clone(input), llm.Item{Type: llm.ItemMessage, Data: llm.Message{Role: llm.RoleUser, Text: strings.Repeat("x", 90000)}})
	for _, bad := range [][]llm.Item{input[:2], changed, large} {
		_, ok := c.adopt(t.Context(), llm.Request{Input: bad}, bg, 9000)
		require.False(t, ok)
	}
	sw.setModel("changed")
	_, ok := c.adopt(t.Context(), llm.Request{Input: input}, bg, 9000)
	require.False(t, ok)
	sw.setModel(bg.model)
	c.pending = compaction.TriggerClear
	_, ok = c.adopt(t.Context(), llm.Request{Input: input}, bg, 9000)
	require.False(t, ok)
	records, _, err := c.log.Records()
	require.NoError(t, err)
	require.Empty(t, records)
}

func TestBackgroundSummaryWithdrawnBeforeClear(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	bg := &backgroundSummary{done: make(chan struct{}), cancel: cancel}
	c := &compactor{background: bg}
	c.reserveClear()
	require.ErrorIs(t, ctx.Err(), context.Canceled)
	require.True(t, bg.discard)
	close(bg.done)
	ready, wait := c.takeBackgroundLocked(compaction.TriggerClear, llm.Request{})
	require.Nil(t, ready)
	require.Nil(t, wait)
	require.Nil(t, c.background)
}
