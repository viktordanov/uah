package compaction

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/viktordanov/uah-core/harness/llm"

	"github.com/viktordanov/uah/internal/llmcall"
)

// overflowRetries bounds how often a summary call that overflows the window
// is retried with less history.
const overflowRetries = 4

// SummaryRequest is what the summary call sends: the (already compacted)
// history without its system message, then the prompt as a user message
// (Codex's when prompt is empty). The system text is returned separately,
// for the call's instructions.
func SummaryRequest(view []llm.Item, prompt string) (system string, input []llm.Item) {
	if prompt == "" {
		prompt = Prompt
	}
	rest := view
	if len(view) > 0 {
		if m, ok := view[0].Data.(llm.Message); ok && m.Role == llm.RoleSystem {
			system, rest = m.Text, view[1:]
		}
	}
	input = append(input, rest...)
	input = append(input, llm.Item{Type: llm.ItemMessage, Data: llm.Message{Role: llm.RoleUser, Text: prompt}})

	return system, input
}

// Trim drops the oldest items until the estimate of the rest is at most
// budget tokens, keeping at least the last item, as Codex drops the oldest
// history when a summary call overflows the window. A tool result whose call
// was dropped becomes a user-role note.
func Trim(items []llm.Item, budget int64) []llm.Item {
	return Estimator{}.Trim(items, budget)
}

// Trim is the package's Trim with this estimator.
func (e Estimator) Trim(items []llm.Item, budget int64) []llm.Item {
	total := e.Tokens(items)
	start := 0
	for start < len(items)-1 && total > budget {
		total -= e.Tokens(items[start : start+1])
		start++
	}
	if start == 0 {
		return items
	}

	return detachOrphans(items[start:])
}

// Summarizer is a summary call: the history as the model sees it (system
// message first) in, the summary out. Summarize is the local one.
type Summarizer func(ctx context.Context, view []llm.Item) (Summary, error)

// Summary is a summary call's result: the text and what the call used.
type Summary struct {
	Text  string
	Usage llm.Usage
}

// SummaryCall configures Summarize.
type SummaryCall struct {
	Adapter llm.Adapter
	// Preparing leaves overflow retries to an actual compaction.
	Preparing bool
	// Model is the model ID; empty lets the adapter pick the live one.
	Model  string
	Effort llm.ReasoningEffort
	// Window is the model's context window in tokens; the history is
	// trimmed to fit it.
	Window   int64
	CacheKey string
	// Prompt ends the call ("": Codex's); see Settings.SummaryPrompt.
	Prompt string
	// Estimate estimates the history for the trim (the zero value is
	// Codex's estimate). The call sends no tools.
	Estimate Estimator
}

// Summarize asks the model for a summary of view with the call's prompt and
// no tools. A history larger than the window has its newest tool outputs
// stubbed first (ElideToFit), then its oldest items dropped, and is trimmed
// further when the provider still reports an overflow. The call has no
// deadline of its own: a summary of a long history at a high effort can take
// many minutes, and the adapter ends a stalled stream.
func Summarize(ctx context.Context, call SummaryCall, view []llm.Item) (Summary, error) {
	// Summaries offer no tools. Remove discovery before trimming so a
	// discarded schema cannot displace a useful result.
	system, input := SummaryRequest(llm.InputForTools(view, nil), call.Prompt)
	history, prompt := input[:len(input)-1], input[len(input)-1]
	est := call.Estimate
	est.Tools = 0
	budget := call.Window - est.Tokens([]llm.Item{prompt}) - est.Tokens([]llm.Item{llmcall.Message(llm.RoleSystem, system)})
	for attempt := 0; ; attempt++ {
		trimmed := history
		if budget > 0 {
			trimmed, _, _ = est.ElideToFit(history, budget)
			trimmed = est.Trim(trimmed, budget)
		}
		res, err := llmcall.Call(ctx, call.Adapter, llmcall.Request{
			Model: call.Model, Effort: call.Effort, Instructions: system,
			Input: append(slices.Clip(trimmed), prompt), CacheKey: call.CacheKey, NoDeadline: true,
		})
		if err == nil {
			return Summary{Text: res.Text, Usage: res.Usage}, nil
		}
		if call.Preparing || !errors.Is(err, llmcall.ErrContextWindow) || attempt == overflowRetries || len(trimmed) <= 1 {
			return Summary{}, fmt.Errorf("failed to summarize the context: %w", err)
		}
		budget = llmcall.NextBudget(est.Tokens(trimmed), err)
	}
}
