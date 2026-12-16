package embedded

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uagent/core"
	"github.com/viktordanov/uah-core/harness/llm"

	"github.com/viktordanov/uah/internal/compaction"
)

// reasoningClient answers with one encrypted reasoning item, which took
// 500 reasoning tokens to make.
type reasoningClient struct{}

func (reasoningClient) Respond(context.Context, llm.Request, llm.RequestOptions) (llm.Response, error) {
	return llm.Response{
		Output: []llm.Item{{ProviderID: "rs_1", Type: llm.ItemReasoning, Data: llm.Reasoning{
			Raw: []byte(`{"type":"reasoning","id":"rs_1","encrypted_content":"` + strings.Repeat("A", 64_000) + `"}`),
		}}},
		Usage: llm.Usage{
			InputTokens: 1_000, OutputTokens: 600, ReasoningTokens: 500,
			Raw: []byte(`{"attribution":{"request_fields":{"tools":{"input_tokens":8578,"cached_tokens":8578}}},"input_tokens":1000}`),
		},
	}, nil
}

func (reasoningClient) Close() error { return nil }

// TestCompactor_EstimatesReasoningByItsTokens: after a response, the
// compactor counts its reasoning item as the reasoning tokens it took,
// where Codex's estimate from the encrypted length counts 11,838, and a
// whole request's tools as the response counted them for the same tools,
// else by their definitions.
func TestCompactor_EstimatesReasoningByItsTokens(t *testing.T) {
	sw, err := newSwitcher("gpt-6-astra", variant{}, 1, func(variant) (Client, error) { return reasoningClient{}, nil })
	require.NoError(t, err)
	c := &compactor{ctx: t.Context(), next: sw, window: 272_000, settings: compaction.Settings{Percent: 90}, emit: func(core.Event) {}}
	sys := llm.Item{Type: llm.ItemMessage, Data: llm.Message{Role: llm.RoleSystem, Text: "sys"}}
	tools := []llm.Tool{{Type: llm.ToolFunction, Name: "Bash", Description: "Run a command.", Parameters: map[string]any{"type": "object"}}}
	resp, err := c.Respond(t.Context(), llm.Request{Input: []llm.Item{sys}, Tools: tools}, llm.RequestOptions{})
	require.NoError(t, err)

	view := append([]llm.Item{sys}, resp.Output...)
	assert.Equal(t, int64(11_838+1), compaction.EstimateTokens(view))
	c.mu.Lock()
	defer c.mu.Unlock()
	assert.Equal(t, int64(500+1), c.estimatorLocked(nil).Tokens(view))
	assert.Equal(t, int64(500+1+8_578), c.estimatorLocked(tools).InUse(view, 0), "the tools as the response counted them")
	other := append(slices.Clone(tools), llm.Tool{Type: llm.ToolFunction, Name: "Read"})
	assert.Equal(t, int64(500+1)+compaction.ToolTokens(other), c.estimatorLocked(other).InUse(view, 0), "other tools are estimated")
	assert.Equal(t, int64(1_600+1), c.estimatorLocked(tools).InUse(append(view, sys), 1_600), "a reported total has the tools already")
}

func TestCompactor_RestoredOutputsInvalidateEarlierUsage(t *testing.T) {
	t.Parallel()
	sw, err := newSwitcher("gpt-6-astra", variant{}, 1, func(variant) (Client, error) { return reasoningClient{}, nil })
	require.NoError(t, err)
	call := func(id string) llm.Item {
		return llm.Item{Type: llm.ItemToolCall, Data: llm.ToolCall{CallID: id, Name: "Bash", Arguments: "{}"}}
	}
	result := func(id, text string) llm.Item {
		return llm.Item{Type: llm.ItemToolResult, Data: llm.ToolResult{CallID: id, Output: []llm.ToolResultOutput{{Kind: llm.ToolResultText, Value: text}}}}
	}
	sys := llm.Item{Type: llm.ItemMessage, Data: llm.Message{Role: llm.RoleSystem, Text: "sys"}}
	large := strings.Repeat("x", 64000)
	for _, prior := range []compaction.Record{
		{Elided: []string{"reused"}},
		{Deleted: []string{"reused", "sibling"}},
	} {
		c := &compactor{next: sw, record: &prior, used: 500, window: 32000, settings: compaction.Settings{Percent: 90, TokenLimit: 10000}}
		input := []llm.Item{sys, call("reused"), result("reused", large)}
		if len(prior.Deleted) > 0 {
			// Restoring the sibling alone takes this view over the limit.
			input = []llm.Item{sys, call("sibling"), call("reused"), result("sibling", large), result("reused", "old")}
		}
		input = append(input, call("other"), result("other", "ok"))
		_, _, due := c.dueLocked(nil, input, nil)
		require.False(t, due)
		require.Equal(t, int64(500), c.used)
		input = append(input, call("reused"), result("reused", "new"))
		trigger, used, due := c.dueLocked(nil, input, nil)
		assert.True(t, due)
		assert.Equal(t, compaction.TriggerAuto, trigger)
		assert.Equal(t, c.estimatorLocked(nil).Request(input), used)
		assert.Zero(t, c.used, "retain the invalidation through a failed or canceled request")
		assert.NotEmpty(t, prior.Hidden(), "a rewind can make the saved record unambiguous again")
		_, _, due = c.dueLocked(nil, input, nil)
		assert.True(t, due)
		c.used = 999 // a response has now measured the restored view
		_, _, due = c.dueLocked(nil, input, nil)
		assert.False(t, due, "respect newer usage for an unchanged view")
	}
}

func TestCompactorDeadlineSizing(t *testing.T) {
	c := &compactor{next: &switcher{model: "m"}, window: 32000, settings: compaction.Settings{Percent: 90, TokenLimit: 10000}}
	input := []llm.Item{
		{Type: llm.ItemMessage, Data: llm.Message{Role: llm.RoleSystem, Text: "system"}},
		{Type: llm.ItemToolCall, Data: llm.ToolCall{CallID: "job", Name: "Bash"}},
		factResult("job", "running"),
	}
	progress := &progressRequest{deadlines: map[marker]deadlineUpdate{
		{id: "job", n: 1}: {call: 1, output: []llm.ToolResultOutput{{Kind: llm.ToolResultText, Value: strings.Repeat("x", 64000)}}},
	}}
	for _, c.used = range []int64{0, 500} {
		_, _, due := c.dueLocked(nil, input, nil)
		require.False(t, due)
		trigger, used, due := c.dueLocked(progress, input, nil)
		require.True(t, due)
		require.Equal(t, compaction.TriggerAuto, trigger)
		require.GreaterOrEqual(t, used, int64(16000))
		require.Nil(t, progress.projected)
	}
	progress.project(input, input, nil, nil)
	retained := &progressRequest{prior: *progress.projected}
	c.used = 0
	_, _, due := c.dueLocked(retained, input, nil)
	require.True(t, due, "full estimate includes retained notes")
	c.used = 9000
	_, _, due = c.dueLocked(retained, input, nil)
	require.False(t, due, "reported usage already includes retained notes")
}
