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
	if !hasUnfinishedOperation(h.items) {
		return nil
	}
	// forkPoint excludes the requesting turn. Commit its staged inputs
	// for reconstruction only, without writing the turn to the child.
	items := append(slices.Clip(h.items), sessionstore.Item{Kind: sessionstore.ItemTurn, Data: session.Turn{ID: "fork"}})
	parent, err := (replaySource{tools: forkShapes{}}).reconstruct(ctx, items)
	if err != nil {
		return err
	}
	open := map[string]bool{}
	for _, pending := range parent.Calls {
		open[pending.Call.CallID] = true
	}
	seen := map[string]bool{}
	for _, item := range parent.Input {
		if call, ok := item.Data.(llm.ToolCall); ok {
			if seen[call.CallID] {
				delete(open, call.CallID)
			}
			seen[call.CallID] = true
		}
	}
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
		rec.ClearedResults = afterForkCancellation(input[1:1+rec.Covered], rec.ClearedResults, open)
		h.records[i] = rec
	}

	return nil
}

func hasUnfinishedOperation(items []sessionstore.Item) bool {
	for _, op := range lastOperations(items) {
		if !finalOperation(op.Status) {
			return true
		}
	}
	return false
}

func afterForkCancellation(covered []llm.Item, pending []string, open map[string]bool) []string {
	// Only release an unambiguous canceled placeholder. Reused IDs can
	// also refer to a different completed call with a result in the tail.
	waiting := map[string]bool{}
	for _, item := range covered {
		if v, ok := item.Data.(llm.ToolResult); ok {
			waiting[v.CallID] = len(v.Output) == 1 && v.Output[0].Value == contextbuilder.ToolCallRunningPayload
		}
	}

	return slices.DeleteFunc(slices.Clone(pending), func(id string) bool {
		return open[id] && waiting[id]
	})
}

// Reconstruct only calls Resolve and TranslateResult. Shape fingerprints
// results by ID; the coordinator itself renders running placeholders.
type forkShapes struct {
	tool.Registry
	tool.Translator
}

func (f forkShapes) Resolve(string) (tool.Translator, bool) { return f, true }

func (forkShapes) TranslateResult(id string, _ tool.CallStatus, _ []operation.Operation) (llm.ToolResult, error) {
	return llm.ToolResult{CallID: id}, nil
}
