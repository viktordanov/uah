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
	t.Parallel()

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
	// The provider's output can be much larger than its placeholder.
	remote := rec
	remote.Summary = ""
	remote.Remote = []byte(`{"type":"compaction"}`)
	remote.Stats = &compaction.Stats{Strategy: compaction.StrategyRemote, SummaryTokens: 9_000}
	bg.record = &remote
	_, ok = c.adopt(t.Context(), llm.Request{Input: input}, bg, 9000)
	require.False(t, ok)
	bg.record = &rec
	c.pending = compaction.TriggerClear
	_, ok = c.adopt(t.Context(), llm.Request{Input: input}, bg, 9000)
	require.False(t, ok)

	// A policy change can land after selection, while the foreground
	// job is still validating the prefix.
	c.pending = ""
	req := llm.Request{Input: input}
	bg.tools, bg.effort = toolsKey(req.Tools), req.Effort()
	bg.done = make(chan struct{})
	close(bg.done)
	_, bg.cancel = context.WithCancel(t.Context())
	c.background = bg
	ready, wait := c.takeBackgroundLocked(compaction.TriggerAuto, req, toolBoundary{})
	require.Nil(t, wait)
	require.Same(t, bg, ready)
	c.cancelBackground()
	_, ok = c.adopt(t.Context(), req, ready, 9000)
	require.False(t, ok)
	records, _, err := c.log.Records()
	require.NoError(t, err)
	require.Empty(t, records)
}

func TestBackgroundSummaryWithdrawnBeforeClear(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	bg := &backgroundSummary{done: make(chan struct{}), cancel: cancel}
	c := &compactor{background: bg}
	c.reserveClear()
	require.ErrorIs(t, ctx.Err(), context.Canceled)
	require.True(t, bg.discard)
	close(bg.done)
	ready, wait := c.takeBackgroundLocked(compaction.TriggerClear, llm.Request{}, toolBoundary{})
	require.Nil(t, ready)
	require.Nil(t, wait)
	require.Nil(t, c.background)
}

func TestBackgroundSummarySkipsRestoredAndUnfinishedHistory(t *testing.T) {
	t.Parallel()

	c := &compactor{responded: true, settings: compaction.Settings{Background: true, Percent: 90}, window: 10000}
	c.anchor = &resumeAnchor{}
	c.prepareLocked(llm.Request{}, llm.RequestOptions{}, toolBoundary{}, 8000)
	require.False(t, c.attempted)
	c.anchor = nil
	c.prepareLocked(llm.Request{}, llm.RequestOptions{}, toolBoundary{open: []marker{{id: "unfinished"}}}, 8000)
	require.False(t, c.attempted)
}
