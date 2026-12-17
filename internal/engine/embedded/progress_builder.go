package embedded

import (
	"slices"

	"github.com/viktordanov/uah-core/harness/contextbuilder"
	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah-core/harness/operation"

	"github.com/viktordanov/uah/internal/compaction"
)

// Keep progress distinct from terminal output even if a command prints
// the coordinator's exact placeholder. Core replaces staged placeholders
// by value, so use a private kind for terminal text inside the builder.
// Build restores ordinary text on its own copy of the request.
const (
	terminalText llm.ToolResultKind = "uah-terminal"
	deadlineText llm.ToolResultKind = "uah-deadline"
)

type progressBuilder struct {
	contextbuilder.Builder

	deadline bool
}

// The coordinator calls Progress immediately before AddToolResult for
// a deadline. Only scheduled calls with a recorded status have a timer.
func (b *progressBuilder) progress(ops []operation.Operation) string {
	b.deadline = true

	return progress(ops)
}

func (b *progressBuilder) AddToolResult(id string, output []llm.ToolResultOutput, running bool) {
	b.AddResult(llm.ToolResult{CallID: id, Output: output}, running)
}

func (b *progressBuilder) AddResult(result llm.ToolResult, running bool) {
	output := result.Output
	if !running && len(output) == 1 && output[0].Kind == llm.ToolResultText {
		output = slices.Clone(output)
		output[0].Kind = terminalText
		if b.deadline {
			output[0].Kind = deadlineText
		}
	}
	b.deadline = false
	result.Output = output
	contextbuilder.AddResult(b.Builder, result, running)
}

func (b *progressBuilder) Build() (contextbuilder.Result, error) {
	built, err := b.Builder.Build()
	for i, item := range built.Request.Input {
		r, ok := item.Data.(llm.ToolResult)
		if !ok || len(r.Output) != 1 || item.ProviderID != "" {
			continue
		}
		switch r.Output[0].Kind {
		case terminalText, deadlineText:
			if r.Output[0].Kind == deadlineText {
				item = compaction.MarkProgress(item)
			}
			r.Output = []llm.ToolResultOutput{{Kind: llm.ToolResultText, Value: r.Output[0].Value}}
			item.Data = r
		case llm.ToolResultText:
			item = compaction.MarkProgress(item)
		}
		built.Request.Input[i] = item
	}

	return built, err
}

// A restored prefix has already been through Build. Protect its terminal
// text from being confused with placeholders on subsequent builds.
func (b *progressBuilder) AddModelResponse(response llm.Response) {
	cloned := false
	for i, item := range response.Output {
		r, ok := item.Data.(llm.ToolResult)
		if !ok || item.ProviderID != "" || len(r.Output) != 1 || r.Output[0].Kind != llm.ToolResultText {
			continue
		}
		if !cloned {
			response.Output = slices.Clone(response.Output)
			cloned = true
		}
		r.Output = []llm.ToolResultOutput{{Kind: terminalText, Value: r.Output[0].Value}}
		response.Output[i].Data = r
	}
	b.Builder.AddModelResponse(response)
}
