package compaction_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/viktordanov/uah-core/harness/llm"

	"github.com/viktordanov/uah/internal/compaction"
)

// encrypted is a reasoning item whose encrypted content has n bytes.
func encrypted(id string, n int) llm.Item {
	return llm.Item{ProviderID: id, Type: llm.ItemReasoning, Data: llm.Reasoning{
		Raw: []byte(`{"type":"reasoning","id":"` + id + `","encrypted_content":"` + strings.Repeat("A", n) + `"}`),
	}}
}

// TestReasoned_SharesTheResponsesReasoningTokens: a response's reasoning
// tokens go to its reasoning items by their encrypted length; a response
// with no usage adds nothing.
func TestReasoned_SharesTheResponsesReasoningTokens(t *testing.T) {
	r := compaction.Reasoned{}
	r.Add([]llm.Item{encrypted("rs_a", 3_000), msg(llm.RoleAssistant, "x"), encrypted("rs_b", 1_000)}, llm.Usage{InputTokens: 900, OutputTokens: 700, ReasoningTokens: 600})
	r.Add([]llm.Item{encrypted("rs_c", 5_000)}, llm.Usage{})
	r.Add([]llm.Item{encrypted("rs_d", 5_000)}, llm.Usage{InputTokens: 900, OutputTokens: 700}) // no reasoning breakdown: the length counts
	noID := encrypted("", 100)
	noID.Data = llm.Reasoning{Raw: []byte(`{"type":"reasoning","id":"rs_raw","encrypted_content":"AAAA"}`)}
	r.Add([]llm.Item{noID}, llm.Usage{OutputTokens: 9, ReasoningTokens: 8})
	plain := llm.Item{ProviderID: "rs_plain", Type: llm.ItemReasoning, Data: llm.Reasoning{Summary: []string{"why"}}}
	r.Add([]llm.Item{plain}, llm.Usage{OutputTokens: 90, ReasoningTokens: 80})
	assert.Equal(t, compaction.Reasoned{"rs_a": 450, "rs_b": 150, "rs_raw": 8}, r, "plaintext reasoning is not replayed, so it counts nothing")
	assert.Zero(t, compaction.Estimator{Reasoned: r}.Tokens([]llm.Item{plain}))
}

// TestEstimator_CountsReasoningByItsTokens: a reasoning item counts its
// response's reasoning tokens when they are known, else its encrypted
// length by the model's ratio, else Codex's estimate; everything else is
// Codex's estimate.
func TestEstimator_CountsReasoningByItsTokens(t *testing.T) {
	items := []llm.Item{msg(llm.RoleUser, strings.Repeat("u", 400)), encrypted("rs_a", 32_000), encrypted("rs_b", 32_000)}
	codex := compaction.EstimateTokens(items)
	assert.Equal(t, int64(100+2*((32_000*3/4-650+3)/4)), codex)
	assert.Equal(t, codex, compaction.Estimator{}.Tokens(items), "the zero estimator is Codex's")
	assert.Equal(t, codex, compaction.Estimator{Model: "gpt-6-astra"}.Tokens(items), "gpt-6-astra has no ratio")

	known := compaction.Reasoned{"rs_a": 700}
	assert.Equal(t, int64(100+700+1_000), compaction.Estimator{Model: "gpt-6.2-astra", Reasoned: known}.Tokens(items), "32 bytes a token on gpt-6.2")
	assert.Equal(t, int64(100+700+5_838), compaction.Estimator{Model: "gpt-6-astra", Reasoned: known}.Tokens(items))
	assert.Equal(t, int64(100+700+5_838), compaction.Estimator{Reasoned: known}.InUse(items, 0), "with no usage, the whole request is estimated")
}

// TestEstimator_CountsTheTools: a whole request's estimate adds its tool
// definitions, which the provider's attribution reports when it has it.
func TestEstimator_CountsTheTools(t *testing.T) {
	tools := []llm.Tool{{Type: llm.ToolFunction, Name: "Bash", Description: strings.Repeat("d", 400), Parameters: map[string]any{"type": "object"}}}
	n := compaction.ToolTokens(tools)
	assert.Greater(t, n, int64(100))
	assert.Less(t, n, int64(140))
	items := []llm.Item{msg(llm.RoleUser, strings.Repeat("u", 400))}
	est := compaction.Estimator{Tools: n}
	assert.Equal(t, 100+n, est.Request(items))
	assert.Equal(t, int64(100), est.Tokens(items), "a part of a request has no tools")
	assert.Equal(t, 100+n, est.InUse(items, 0))

	got, ok := compaction.ReportedToolTokens(llm.Usage{Raw: []byte(`{"attribution":{"items":{},"request_fields":{"tools":{"input_tokens":8578,"cached_tokens":8578}}}}`)})
	assert.True(t, ok)
	assert.Equal(t, int64(8_578), got)
	_, ok = compaction.ReportedToolTokens(llm.Usage{Raw: []byte(`{"input_tokens":5}`)})
	assert.False(t, ok)
	_, ok = compaction.ReportedToolTokens(llm.Usage{})
	assert.False(t, ok)
}
