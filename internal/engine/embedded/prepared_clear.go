package embedded

import (
	"slices"
	"sync/atomic"

	"github.com/viktordanov/uah-core/harness/inbox"
	"github.com/viktordanov/uah-core/harness/session"
	"github.com/viktordanov/uah-core/harness/sessionstore"

	"github.com/viktordanov/uah/internal/compaction"
)

// A clear with preparation off has no fresh baseline in the session log.
// Anchor it to a covered response or developer input. Their IDs survive
// a fork, unlike sequence numbers and timestamps. Do not anchor to the
// pending user input or current turn: rewinding it keeps the clear.
func contextBoundary(item sessionstore.Item) string {
	switch d := item.Data.(type) {
	case sessionstore.ModelResponse:
		return "response:" + string(d.TurnID)
	case inbox.Input:
		if d.Kind == inbox.InputDeveloper {
			return "developer:" + string(d.ID)
		}
	}

	return ""
}

// trackContextBoundary also follows a live run. Only a completed clear
// writes the boundary, as part of its existing compaction record.
func trackContextBoundary(log *logStore, cuts compaction.Cuts) func() string {
	var latest atomic.Value
	latest.Store("")
	for _, item := range slices.Backward(log.items) {
		if key := contextBoundary(item); key != "" && !cuts.Hides(uint64(item.Sequence)) {
			latest.Store(key)

			break
		}
	}
	log.AddObserver(func(_ session.ID, item sessionstore.Item) {
		if key := contextBoundary(item); key != "" {
			latest.Store(key)
		}
	})

	return func() string {
		key, _ := latest.Load().(string)

		return key
	}
}

// A rewind can invalidate the most recent clear. Find the newest boundary
// still present in the history and ignore every rule and task before it.
func afterContextReset(items []sessionstore.Item, cuts compaction.Cuts, records []compaction.Record) []sessionstore.Item {
	var boundaries map[string]bool
	for _, rec := range records {
		if rec.ResetContext != "" {
			if boundaries == nil {
				boundaries = make(map[string]bool)
			}
			boundaries[rec.ResetContext] = true
		}
	}
	if len(boundaries) != 0 {
		for i, item := range slices.Backward(items) {
			if boundaries[contextBoundary(item)] && !cuts.Hides(uint64(item.Sequence)) {
				return items[i+1:]
			}
		}
	}

	return items
}
