package compaction

import (
	"maps"
	"slices"

	"github.com/viktordanov/uah-core/harness/contextbuilder"
	"github.com/viktordanov/uah-core/harness/llm"
)

// The context builder creates result items without provider IDs. Reserve
// one internally for progress, including when a checkpoint seeds replay.
// It never enters a fingerprint or leaves uah in a model request.
const progressID = "\x00uah:tool-progress"

// MarkProgress records the coordinator's signal, never a guess from text.
func MarkProgress(item llm.Item) llm.Item {
	item.ProviderID = progressID

	return item
}

// ClearProgress reports whether this result leaves a terminal result due.
func ClearProgress(item llm.Item) bool {
	return item.Type == llm.ItemToolResult && item.ProviderID == progressID
}

// WithoutProgressMarks preserves the builder's input and any provider IDs.
func WithoutProgressMarks(items []llm.Item) []llm.Item {
	if i := slices.IndexFunc(items, ClearProgress); i >= 0 {
		items = slices.Clone(items)
		for j := i; j < len(items); j++ {
			if ClearProgress(items[j]) {
				items[j].ProviderID = ""
			}
		}
	}

	return items
}

// Both kinds of progress can disappear: a rewind can remove the turn
// that committed the running placeholder even before the deadline.
func (rec *Record) saveClearShape(input []llm.Item) error {
	rec.MarkedProgress = true
	if rec.Covered == 0 {
		return nil
	}
	covered := input[1 : 1+rec.Covered]
	if !slices.ContainsFunc(covered, ClearProgress) {
		return nil
	}
	stable, _ := clearPrefix(covered, len(covered))
	var err error
	rec.StableCovered = len(stable)
	rec.StableShape, err = Shape(stable)

	return err
}

// RestoreClear translates a saved clear back to raw builder positions.
// Check even a matching raw shape: the last deadline and the late result
// have the same call ID, so the latter could otherwise be counted twice.
func (rec Record) RestoreClear(input []llm.Item) (Record, bool) {
	if !rec.MarkedProgress || rec.StableShape == "" || rec.StableCovered <= 0 || rec.StableCovered >= rec.Covered ||
		rec.Covered != rec.Floor || !rec.validRange() || len(input) <= rec.StableCovered {
		return rec, false
	}
	stable, n := clearPrefix(input[1:min(len(input), 1+rec.Covered)], rec.StableCovered)
	if n == rec.Covered && rec.matches(input[1:1+n]) == nil {
		return rec, false
	}
	if !rec.matchesStable(stable) {
		return rec, false
	}
	cut, err := NewRecordCovering(input, n, "", TriggerClear, "", rec.At)
	if err != nil {
		return rec, false
	}
	rec.Covered, rec.Floor, rec.Hash, rec.Shape = n, n, cut.Hash, cut.Shape
	rec.StableCovered, rec.StableShape = 0, ""

	return rec, true
}

func (rec Record) matchesStable(stable []llm.Item) bool {
	if len(stable) != rec.StableCovered {
		return false
	}
	shape, err := Shape(stable)

	return err == nil && shape == rec.StableShape
}

func clearPrefix(items []llm.Item, count int) ([]llm.Item, int) {
	stable := make([]llm.Item, 0, min(count, len(items)))
	for i, item := range items {
		if ClearProgress(item) {
			continue
		}
		if len(stable) == count {
			return stable, i
		}
		stable = append(stable, item)
	}

	return stable, len(items)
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
			if ClearProgress(item) {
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
