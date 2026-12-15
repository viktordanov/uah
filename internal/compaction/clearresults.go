package compaction

import (
	"maps"
	"slices"

	"github.com/viktordanov/uah-core/harness/contextbuilder"
	"github.com/viktordanov/uah-core/harness/llm"
)

// afterClear projects the raw tail or, when advancing a summary, saves
// the same state at the new cut. The builder commits calls ahead of
// staged results. A reused ID before the first terminal result leaves
// both results ambiguous, regardless of which one arrives first.
func (rec Record) afterClear(items []llm.Item, next *Record) []llm.Item {
	if len(rec.ClearedResults)+len(rec.OverlappingResults) == 0 {
		return items
	}
	pending, ambiguous := set(rec.ClearedResults), set(rec.OverlappingResults)
	var visible []llm.Item
	for _, item := range items {
		switch v := item.Data.(type) {
		case llm.ToolCall:
			if pending[v.CallID] {
				delete(pending, v.CallID)
				ambiguous[v.CallID] = true
			}
		case llm.ToolResult:
			if pending[v.CallID] {
				if len(v.Output) != 1 || v.Output[0].Value != contextbuilder.ToolCallRunningPayload {
					delete(pending, v.CallID)
				}
				continue
			}
			if ambiguous[v.CallID] {
				// Keep the new call paired without guessing at its output.
				item.Data = llm.ToolResult{CallID: v.CallID, Output: []llm.ToolResultOutput{{
					Kind: llm.ToolResultText, Value: "Result withheld: this call ID overlaps a cleared desktop action.",
				}}}
			}
		}
		if next == nil {
			visible = append(visible, item)
		}
	}
	if next != nil {
		next.ClearedResults = slices.Sorted(maps.Keys(pending))
		next.OverlappingResults = slices.Sorted(maps.Keys(ambiguous))
	}

	return visible
}
