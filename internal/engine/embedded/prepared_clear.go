package embedded

import (
	"slices"
	"strings"
	"sync/atomic"

	"github.com/viktordanov/uagent/core"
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

// A replacement baseline can reach the journal while the previous
// request is still answering. If it is the last answer of the run,
// there might never be a turn on which to apply the reserved clear.
// Only a matching durable compaction consumes this marker.
const clearBaseline = "clear-"

func replacementID(batch []core.UserInput) string {
	if len(batch) > 0 && strings.HasPrefix(batch[0].ID, preparedID+clearBaseline) {
		return batch[0].ID
	}

	return ""
}

func restoredBoundary(items []sessionstore.Item, cuts compaction.Cuts) (boundary clearBoundary) {
	for _, item := range items {
		if !cuts.Hides(uint64(item.Sequence)) {
			boundary.advance(item)
		}
	}

	return boundary
}

func resetBaseline(clearing bool, recovery *liveClear) bool {
	return clearing && recovery == nil
}

// A crash can strand unanswered tasks on either side of the marker.
// Restore the original cut and let normal preparation refresh the
// surviving baseline. A response consumes the pending tasks. Keep the
// final boundary as well, in case another clear precedes that response.
func recoverClear(items []sessionstore.Item, cuts compaction.Cuts, id string) (*liveClear, clearBoundary) {
	if id == "" {
		return nil, clearBoundary{}
	}
	var before clearBoundary
	var pending *liveClear
	for _, item := range items {
		if cuts.Hides(uint64(item.Sequence)) {
			continue
		}
		in, ok := item.Data.(inbox.Input)
		switch {
		case item.Kind == sessionstore.ItemModelResponse:
			before.unanswered, before.anchor, pending = 0, "", nil
		case ok && in.Kind == inbox.InputExternal:
			if before.unanswered == 0 {
				before.anchor = before.stable
			}
			before.unanswered++
		case ok && in.Kind == inbox.InputDeveloper && string(in.ID) == id:
			if before.unanswered == 0 {
				before.anchor = before.stable
			}
			pending = &liveClear{before: before}
		}
		before.advance(item)
	}
	if before.unanswered == 0 || pending == nil {
		return nil, clearBoundary{}
	}

	return pending, before
}

func pendingClear(items []sessionstore.Item, cuts compaction.Cuts, records []compaction.Record) string {
	var response bool
	for _, item := range slices.Backward(items) {
		if cuts.Hides(uint64(item.Sequence)) {
			continue
		}
		switch item.Kind {
		case sessionstore.ItemModelResponse:
			response = true
		case sessionstore.ItemTurn:
			// A later turn already answered with the clear in force.
			// Losing the compaction file must not erase newer turns.
			if response {
				return ""
			}
		}
		in, ok := item.Data.(inbox.Input)
		if !ok || in.Kind != inbox.InputDeveloper || !strings.HasPrefix(string(in.ID), preparedID+clearBaseline) {
			continue
		}
		id := string(in.ID)
		for _, rec := range slices.Backward(records) {
			if rec.ClearBaseline == id {
				return ""
			}
		}

		return id
	}

	return ""
}
