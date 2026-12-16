package embedded

import (
	"context"
	"slices"

	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah-core/harness/operation"
	"github.com/viktordanov/uah-core/harness/session"
	"github.com/viktordanov/uah-core/harness/sessionstore"
	"github.com/viktordanov/uah-core/harness/tool"
	"github.com/viktordanov/uah-core/harness/tool/bash"

	"github.com/viktordanov/uah/internal/compaction"
)

// Forks cancel open operations in place. The child's result has the same
// call ID as the parent's placeholder, but is no longer progress. Locate
// the cut in the parent's replay before that distinction disappears.
func (h forkHistory) reconcileCanceled(ctx context.Context) error {
	if !slices.ContainsFunc(h.records, func(r compaction.Record) bool {
		return r.StableShape != "" || len(r.ClearedResults) > 0
	}) {
		return nil
	}
	last := lastOperations(h.items)
	if !hasUnfinishedOperation(last) {
		return nil
	}
	// forkPoint excludes the requesting turn. Commit its staged inputs
	// for reconstruction only, without writing the turn to the child.
	items := append(slices.Clip(h.items), sessionstore.Item{Kind: sessionstore.ItemTurn, Data: session.Turn{ID: "fork"}})
	parent, err := (replaySource{tools: forkShapes{}}).reconstruct(ctx, items)
	if err != nil {
		return err
	}
	for i, item := range items {
		if status, ok := item.Data.(sessionstore.ToolCallStatus); ok {
			status.Operations = forkOperations(status.Operations, last)
			items[i].Data = status
		}
	}
	child, err := (replaySource{tools: forkShapes{}}).reconstruct(ctx, items)
	if err != nil {
		return err
	}
	fork := append([]llm.Item{{}}, child.Input...)
	input := append([]llm.Item{{}}, parent.Input...)
	for i, rec := range h.records {
		if rec.StableShape == "" && len(rec.ClearedResults) == 0 {
			continue
		}
		rec, _ = rec.RestoreClear(input)
		if _, err := compaction.Apply(input, rec); err != nil {
			continue // leave stale summaries for the usual fallback
		}
		rec.StableCovered, rec.StableShape = 0, ""
		if _, err := compaction.Apply(fork, rec); err != nil {
			continue
		}
		// The shape checks above ensure identical slots and call IDs.
		// Only consume cancellations inside the cut. In an overlap,
		// count local results first, just as Record.afterClear does.
		canceled := map[string]int{}
		for j, item := range input[1 : 1+rec.Covered] {
			if r, ok := item.Data.(llm.ToolResult); ok && compaction.ClearProgress(r) {
				if result, ok := child.Input[j].Data.(llm.ToolResult); ok && !compaction.ClearProgress(result) {
					canceled[r.CallID]++
				}
			}
		}
		rec.OverlappingResults = consumeCanceled(rec.OverlappingResults, canceled)
		rec.ClearedResults = consumeCanceled(rec.ClearedResults, canceled)
		h.records[i] = rec
	}

	return nil
}

func hasUnfinishedOperation(last map[operation.ID]operation.Operation) bool {
	for _, op := range last {
		if !finalOperation(op.Status) {
			return true
		}
	}

	return false
}

func consumeCanceled(ids []string, canceled map[string]int) []string {
	return slices.DeleteFunc(slices.Clone(ids), func(id string) bool {
		if canceled[id] == 0 {
			return false
		}
		canceled[id]--

		return true
	})
}

// The progress-free shape also depends on the rendered result. Preserve
// a shell or MCP result that looks like progress so RestoreClear cannot
// move the cut in front of it. These translators only decode saved state.
type forkShapes struct {
	tool.Registry
	tool.Translator
}

func (f forkShapes) Resolve(string) (tool.Translator, bool) { return f, true }

func (forkShapes) TranslateResult(id string, status tool.CallStatus, ops []operation.Operation) (llm.ToolResult, error) {
	if len(ops) == 1 && ops[0].Status == operation.StatusCompleted {
		switch ops[0].Type {
		case operation.TypeShell:
			return sandboxedBash{Translator: bash.New(bash.Config{})}.TranslateResult(id, status, ops)
		case operation.TypeRemoteJob:
			if plan, err := operation.DecodeRemoteJobState(ops[0]); err == nil && plan.Plan.Type == mcpPlanType {
				return mcpTranslator{}.TranslateResult(id, status, ops)
			}
		}
	}

	return llm.ToolResult{CallID: id}, nil
}
