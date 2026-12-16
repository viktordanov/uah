package embedded

import (
	"context"
	"slices"

	"github.com/viktordanov/uah-core/harness/contextbuilder"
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
func (h *forkHistory) reconcileCanceled(ctx context.Context) error {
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
	child, err := (replaySource{tools: forkShapes{last: last}}).reconstruct(ctx, items)
	if err != nil {
		return err
	}
	fork := append([]llm.Item{{}}, child.Input...)
	input := append([]llm.Item{{}}, parent.Input...)
	records := make([]compaction.Record, 0, len(h.records))
	for _, rec := range h.records {
		if rec.StableShape == "" && len(rec.ClearedResults) == 0 {
			records = append(records, rec)
			continue
		}
		rec, _ = rec.RestoreClear(input)
		if _, err := compaction.Apply(input, rec); err != nil {
			if rec.Trigger == compaction.TriggerClear {
				return err
			}
			continue // discard a stale summary, not its clear
		}
		n, canceled, ok := forkCut(parent.Input[:rec.Covered], child.Input)
		if !ok {
			return compaction.ErrMismatch
		}
		if n != rec.Covered {
			if rec.Floor != rec.Covered {
				// An advancing summary has raw notice offsets. Fall back
				// to the translated clear rather than moving its notices.
				continue
			}
			cut, err := compaction.NewRecordCovering(fork, n, "", compaction.TriggerClear, "", rec.At)
			if err != nil {
				return err
			}
			rec.Covered, rec.Floor, rec.Hash, rec.Shape = n, n, cut.Hash, cut.Shape
		}
		rec.StableCovered, rec.StableShape = 0, ""
		if _, err := compaction.Apply(fork, rec); err != nil {
			return err
		}
		rec.OverlappingResults = consumeCanceled(rec.OverlappingResults, canceled)
		rec.ClearedResults = consumeCanceled(rec.ClearedResults, canceled)
		records = append(records, rec)
	}
	h.records = records

	return nil
}

// A same-ID completion can evict a staged placeholder in the parent.
// Fork cancellation instead inserts a terminal result before it. Advance
// past insertions without consuming the displaced parent result.
func forkCut(covered, child []llm.Item) (int, map[string]int, bool) {
	canceled := map[string]int{}
	j := 0
	for i, item := range covered {
		parent, result := item.Data.(llm.ToolResult)
		for {
			if j == len(child) {
				return 0, nil, false
			}
			v, ok := child[j].Data.(llm.ToolResult)
			j++
			if ok && len(v.Output) == 1 && v.Output[0].Kind == forkCancellation {
				canceled[v.CallID]++
				if result && v.CallID == parent.CallID && len(parent.Output) == 1 && parent.Output[0].Value == contextbuilder.ToolCallRunningPayload {
					// A terminal command can also print the exact running
					// text. Do not leave its displaced copy outside the cut.
					if i == len(covered)-1 && j < len(child) {
						if next, ok := child[j].Data.(llm.ToolResult); ok && next.CallID == v.CallID && slices.Equal(parent.Output, next.Output) {
							j++
						}
					}
					break
				}

				continue
			}
			if ok != result || ok && v.CallID != parent.CallID || item.Type != child[j-1].Type {
				return 0, nil, false
			}

			break
		}
	}

	return j, canceled, true
}

// Only the comparison replay uses this kind; it is never persisted.
const forkCancellation llm.ToolResultKind = "fork-cancellation"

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

	last map[operation.ID]operation.Operation
}

func (f forkShapes) Resolve(string) (tool.Translator, bool) { return f, true }

func (f forkShapes) TranslateResult(id string, status tool.CallStatus, ops []operation.Operation) (llm.ToolResult, error) {
	for _, op := range ops {
		if original, ok := f.last[op.ID]; ok && !finalOperation(original.Status) {
			return llm.ToolResult{CallID: id, Output: []llm.ToolResultOutput{{Kind: forkCancellation}}}, nil
		}
	}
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
