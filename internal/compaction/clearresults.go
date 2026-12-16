package compaction

import (
	"maps"
	"slices"
	"strings"

	"github.com/viktordanov/uah-core/harness/contextbuilder"
	"github.com/viktordanov/uah-core/harness/llm"
)

// ClearProgress recognizes the coordinator's running placeholder and its
// deadline update. Neither consumes a pending desktop result. A command
// printing the same text can only cause more output to be withheld.
func ClearProgress(result llm.ToolResult) bool {
	if len(result.Output) != 1 {
		return false
	}
	text := result.Output[0].Value

	return text == contextbuilder.ToolCallRunningPayload ||
		strings.HasPrefix(text, "Still running after ") && strings.Contains(text, ". The call continues in the background, and its result arrives in a later turn.")
}

// afterClear projects the raw tail or, when advancing a summary, saves
// the same state at the new cut. The builder commits calls ahead of
// staged results. A reused ID before the first terminal result leaves
// both results ambiguous, regardless of which one arrives first.
func (rec Record) afterClear(items []llm.Item, next *Record) []llm.Item {
	if len(rec.ClearedResults)+len(rec.OverlappingResults) == 0 {
		return items
	}
	// Count occurrences, not just IDs. Each new call during an overlap
	// needs one local result, and each cleared call needs none. We cannot
	// tell their completion order, so consume the local results first.
	pending, overlap := counts(rec.ClearedResults), counts(rec.OverlappingResults)
	seen := map[string]int{}
	placeholder := map[string]bool{}
	var visible []llm.Item
	for _, item := range items {
		switch v := item.Data.(type) {
		case llm.ToolCall:
			if pending[v.CallID] > 0 {
				seen[v.CallID]++
				if rec.SupersededCalls[v.CallID][seen[v.CallID]] {
					continue
				}
				overlap[v.CallID]++
				placeholder[v.CallID] = true
			}
		case llm.ToolResult:
			id := v.CallID
			if pending[id] == 0 {
				break
			}
			if ClearProgress(v) {
				// The progress could belong to the cleared command. Pair
				// the visible call without revealing any of its output or
				// consuming either outstanding terminal result.
				if !placeholder[id] {
					continue
				}
				delete(placeholder, id)
				item.Data = llm.ToolResult{CallID: id, Output: []llm.ToolResultOutput{{
					Kind: llm.ToolResultText, Value: contextbuilder.ToolCallRunningPayload,
				}}}

				break
			}
			delete(placeholder, id)
			if overlap[id] == 0 {
				pending[id]--
				continue
			}
			overlap[id]--
			item.Data = llm.ToolResult{CallID: id, Output: []llm.ToolResultOutput{{
				Kind: llm.ToolResultText, Value: "Result withheld: this call ID overlaps a cleared desktop action.",
			}}}
		}
		if next == nil {
			visible = append(visible, item)
		}
	}
	if next != nil {
		next.ClearedResults = occurrences(pending)
		next.OverlappingResults = occurrences(overlap)
		// Measurement and the window check project the retained tail
		// before the engine rebuilds the markers from the turn log.
		next.SupersededCalls = rec.remainingDuplicates(pending, seen)
	}

	return visible
}

func (rec Record) remainingDuplicates(pending, seen map[string]int) map[string]map[int]bool {
	if len(rec.SupersededCalls) == 0 {
		return nil
	}
	out := make(map[string]map[int]bool)
	for id, markers := range rec.SupersededCalls {
		if pending[id] == 0 {
			continue
		}
		for n := range markers {
			if n > seen[id] {
				if out[id] == nil {
					out[id] = map[int]bool{}
				}
				out[id][n-seen[id]] = true
			}
		}
	}

	return out
}

func counts(ids []string) map[string]int {
	out := make(map[string]int, len(ids))
	for _, id := range ids {
		out[id]++
	}

	return out
}

func occurrences(counts map[string]int) []string {
	var out []string
	for _, id := range slices.Sorted(maps.Keys(counts)) {
		for range counts[id] {
			out = append(out, id)
		}
	}

	return out
}
