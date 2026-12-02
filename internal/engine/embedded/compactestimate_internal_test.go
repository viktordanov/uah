package embedded

import (
	"context"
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
		Usage: llm.Usage{InputTokens: 1_000, OutputTokens: 600, ReasoningTokens: 500},
	}, nil
}

func (reasoningClient) Close() error { return nil }

// TestCompactor_EstimatesReasoningByItsTokens: after a response, the
// compactor counts its reasoning item as the reasoning tokens it took,
// where Codex's estimate from the encrypted length counts 11,838.
func TestCompactor_EstimatesReasoningByItsTokens(t *testing.T) {
	sw, err := newSwitcher("gpt-6-astra", variant{}, 1, func(variant) (Client, error) { return reasoningClient{}, nil })
	require.NoError(t, err)
	c := &compactor{ctx: t.Context(), next: sw, window: 272_000, settings: compaction.Settings{Percent: 90}, emit: func(core.Event) {}}
	sys := llm.Item{Type: llm.ItemMessage, Data: llm.Message{Role: llm.RoleSystem, Text: "sys"}}
	resp, err := c.Respond(t.Context(), llm.Request{Input: []llm.Item{sys}}, llm.RequestOptions{})
	require.NoError(t, err)

	view := append([]llm.Item{sys}, resp.Output...)
	assert.Equal(t, int64(11_838+1), compaction.EstimateTokens(view))
	c.mu.Lock()
	defer c.mu.Unlock()
	assert.Equal(t, int64(500+1), c.estimatorLocked().InUse(view, 0))
}
