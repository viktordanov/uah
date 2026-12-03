package compaction

import (
	"encoding/json/v2"
	"math"

	"github.com/viktordanov/uah-core/harness/llm"
)

// imageBytes is Codex's estimate for one image (RESIZED_IMAGE_BYTES_ESTIMATE
// in codex-rs/core/src/context_manager/history.rs), about 1,844 tokens.
const imageBytes = 7373

// InUse is the context a request uses, as Codex counts it
// (ContextManager::get_total_token_usage): the last response's total tokens
// plus an estimate of the items added after the last item the model
// produced. When the last response reported no usage (lastTotal <= 0: none
// yet, a provider without usage, or right after a compaction), the whole
// request is estimated.
func InUse(view []llm.Item, lastTotal int64) int64 {
	return Estimator{}.InUse(view, lastTotal)
}

// InUse is the package's InUse with this estimator.
func (e Estimator) InUse(view []llm.Item, lastTotal int64) int64 {
	if lastTotal <= 0 {
		return e.Request(view)
	}
	start := len(view)
	for start > 0 && !modelGenerated(view[start-1]) {
		start--
	}

	return lastTotal + e.Tokens(view[start:])
}

// EstimateTokens is Codex's estimate of the tokens items take in a request:
// the model-visible bytes divided by four, rounded up. It counts encrypted
// reasoning from its length as Codex does, which is several times too
// high (see Estimator).
func EstimateTokens(items []llm.Item) int64 {
	return Estimator{}.Tokens(items)
}

// Estimator estimates the tokens items take in a request to Model. It is
// Codex's estimate (EstimateTokens), except for an encrypted reasoning
// item: the provider counts about one input token for each reasoning
// token the item took to make (on the owner's sessions, 1.01 at the median
// on gpt-6-astra and gpt-6.2-astra, from the usage's per-item
// attribution), while Codex's estimate from the encrypted length is 1.4
// to 5 times that. So a reasoning item counts the reasoning tokens
// Reasoned has for it; an item it lacks counts its encrypted length
// divided by ReasoningBytesPerToken for the model, or Codex's estimate
// when the model has no ratio. The zero Estimator is Codex's estimate.
//
// Tools is the tokens of the request's tool definitions, which a request
// estimate (Request) adds and Codex's leaves out: 6,300 to 27,000 tokens
// on the owner's sessions. Set it with ToolTokens, or better with the
// count a response reported for the same tools (ReportedToolTokens).
type Estimator struct {
	Model    string
	Reasoned Reasoned
	Tools    int64
}

// Request is the estimate of a whole request with items as its input: the
// items and the tool definitions. Tokens is for a part of one.
func (e Estimator) Request(items []llm.Item) int64 {
	return e.Tokens(items) + e.Tools
}

// ToolTokens is the estimate of tool definitions as Codex estimates text:
// their JSON bytes divided by four. The provider's own count can be
// higher (a hosted tool's instructions are not in its definition), so use
// ReportedToolTokens when a response gave it for the same tools.
func ToolTokens(tools []llm.Tool) int64 {
	var total int64
	for _, t := range tools {
		b, err := json.Marshal(t)
		if err == nil {
			total += (int64(len(b)) + bytesPerToken - 1) / bytesPerToken
		}
	}

	return total
}

// ReportedToolTokens is the tokens the provider counted for the request's
// tool definitions, from the usage's per-item attribution
// (request_fields.tools.input_tokens, which the OpenAI Responses API
// sends on openai-codex); ok is false when the usage has none.
func ReportedToolTokens(u llm.Usage) (tokens int64, ok bool) {
	var raw struct {
		Attribution struct {
			RequestFields struct {
				Tools *struct {
					InputTokens int64 `json:"input_tokens"`
				} `json:"tools"`
			} `json:"request_fields"`
		} `json:"attribution"`
	}
	if len(u.Raw) == 0 || json.Unmarshal(u.Raw, &raw) != nil || raw.Attribution.RequestFields.Tools == nil {
		return 0, false
	}

	return raw.Attribution.RequestFields.Tools.InputTokens, true
}

// Tokens is the estimate of items.
func (e Estimator) Tokens(items []llm.Item) int64 {
	var total int64
	for _, item := range items {
		if r, ok := item.Data.(llm.Reasoning); ok {
			total += e.reasoningTokens(item, r)

			continue
		}
		total += (itemBytes(item) + bytesPerToken - 1) / bytesPerToken
	}

	return total
}

// reasoningTokens is the estimate of one reasoning item.
func (e Estimator) reasoningTokens(item llm.Item, r llm.Reasoning) int64 {
	if n, ok := e.Reasoned[reasoningID(item, r)]; ok {
		return n
	}
	if ratio := ReasoningBytesPerToken(e.Model); ratio > 0 {
		return int64(math.Ceil(float64(len(encryptedContent(r))) / ratio))
	}

	return (reasoningBytes(r) + bytesPerToken - 1) / bytesPerToken
}

// Reasoned are the reasoning tokens behind each reasoning item, by the
// item's ID: the reasoning tokens its response reported, shared among the
// response's reasoning items by their encrypted length.
type Reasoned map[string]int64

// Add records the reasoning items of a response's output with the
// response's usage. A response that reported no reasoning tokens (no
// usage, or usage without the reasoning breakdown) adds nothing, so its
// items keep the estimate from their length.
func (r Reasoned) Add(output []llm.Item, usage llm.Usage) {
	if usage.ReasoningTokens <= 0 {
		return
	}
	type part struct {
		id    string
		bytes int64
	}
	var parts []part
	var total int64
	for _, item := range output {
		if d, ok := item.Data.(llm.Reasoning); ok {
			// Plaintext reasoning is not replayed, so it counts nothing.
			if id, n := reasoningID(item, d), int64(len(encryptedContent(d))); id != "" && n > 0 {
				parts = append(parts, part{id, n})
				total += n
			}
		}
	}
	for _, p := range parts {
		r[p.id] = usage.ReasoningTokens * p.bytes / total
	}
}

// reasoningID is a reasoning item's provider ID.
func reasoningID(item llm.Item, r llm.Reasoning) string {
	if item.ProviderID != "" || len(r.Raw) == 0 {
		return item.ProviderID
	}
	var raw struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(r.Raw, &raw)

	return raw.ID
}

func modelGenerated(item llm.Item) bool {
	switch d := item.Data.(type) {
	case llm.Message:
		return d.Role == llm.RoleAssistant
	case llm.ToolCall, llm.Reasoning:
		return true
	}

	return false
}

// itemBytes is the model-visible size of one item, as Codex's
// estimate_response_item_model_visible_bytes counts it.
func itemBytes(item llm.Item) int64 {
	switch d := item.Data.(type) {
	case llm.Message:
		return int64(len(d.Text))
	case llm.ToolCall:
		return int64(len(d.Name) + len(d.Arguments))
	case llm.ToolResult:
		n := int64(len(d.CallID))
		for _, o := range d.Output {
			if o.Kind == llm.ToolResultImage {
				n += imageBytes
			} else {
				n += int64(len(o.Value))
			}
		}

		return n
	case llm.Reasoning:
		return reasoningBytes(d)
	}

	return 0
}

// reasoningBytes counts encrypted reasoning as Codex does (3/4 of the
// encoded length, less 650); plaintext reasoning is not replayed.
func reasoningBytes(r llm.Reasoning) int64 {
	return max(int64(len(encryptedContent(r)))*3/4-650, 0)
}

// encryptedContent is a reasoning item's encrypted content ("": none).
func encryptedContent(r llm.Reasoning) string {
	var raw struct {
		EncryptedContent string `json:"encrypted_content"`
	}
	if len(r.Raw) == 0 || json.Unmarshal(r.Raw, &raw) != nil {
		return ""
	}

	return raw.EncryptedContent
}
