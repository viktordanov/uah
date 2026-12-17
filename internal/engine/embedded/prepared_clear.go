package embedded

import (
	"slices"
	"strings"
	"sync/atomic"

	"github.com/google/uuid"
	"github.com/viktordanov/uah-core/harness/inbox"
	"github.com/viktordanov/uah-core/harness/session"
	"github.com/viktordanov/uah-core/harness/sessionstore"
	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/contextprep"
	"github.com/viktordanov/uah/internal/engine"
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
const (
	clearBaseline   = "clear-"
	idleBaseline    = "idle-"
	bareBaseline    = "bare-"
	clearRequestTag = ".request-"
)

// Separate an interrupted task from the new user input on an idle
// clear without preparation. The empty marker never reaches the model.
// Its ID lets replay recover the same cut before any response arrives.
func (b *clearBoundary) separateIdle(messages []core.UserInput, request string) ([]core.UserInput, string) {
	if b.unanswered == 0 {
		return messages, ""
	}
	in := contextMessage(contextprep.Empty)
	in.ID = markClear(bareBaseline+strings.TrimPrefix(in.ID, preparedID), ensureClearID(request), true)
	b.unanswered, b.anchor = 0, ""

	return append([]core.UserInput{in}, messages...), in.ID
}

// Legacy pending requests and direct engine callers may omit the ID.
func ensureClearID(id string) string {
	if id == "" {
		return uuid.NewString()
	}

	return id
}

// Keep the optional live task digest first. A retry can write another
// baseline, so retain the input's unique ID as well as the request ID.
func markClear(id, request string, idle bool) string {
	name, versions, _ := strings.Cut(strings.TrimPrefix(id, preparedID), ":")
	if idle {
		name = idleBaseline + name
	}

	return preparedID + clearBaseline + name + clearRequestTag + request + ":" + versions
}

func clearRequestID(id string) string {
	name, _, _ := strings.Cut(strings.TrimPrefix(id, preparedID), ":")
	_, request, _ := strings.Cut(name, clearRequestTag)

	return request
}

// Older idle markers directly follow the run's opening settings. A live
// clear without any named paths also lacked a live task digest.
func idleClear(items []sessionstore.Item, i int, id string) bool {
	name, marked := strings.CutPrefix(id, preparedID+clearBaseline)
	if !marked || strings.HasPrefix(name, liveBaseline) {
		return false
	}
	if strings.HasPrefix(name, idleBaseline) {
		return true
	}
	if i == 0 || items[i-1].Sequence+1 != items[i].Sequence || clearRequestID(id) != "" {
		return false
	}
	in, ok := items[i-1].Data.(inbox.Input)

	return ok && in.Kind == inbox.InputControl && (strings.HasPrefix(string(in.ID), discoveryOn) || strings.HasPrefix(string(in.ID), discoveryOff))
}

func replacementID(batch []core.UserInput) string {
	if len(batch) > 0 && strings.HasPrefix(batch[0].ID, preparedID+clearBaseline) {
		return batch[0].ID
	}

	return ""
}

func resetBaseline(clearing bool, recovery *liveClear) bool {
	return clearing && recovery == nil
}

// Restore all unanswered input, including a task interrupted before
// any clear. A live clear can still arrive before the first response
// of this run. For a journaled clear, also restore its original cut.
func restoredBoundary(items []sessionstore.Item, cuts compaction.Cuts, id string, prepared bool) (*liveClear, clearBoundary) {
	if id == "" && !prepared {
		return nil, clearBoundary{}
	}
	var before clearBoundary
	var pending *liveClear
	for i, item := range items {
		if cuts.Hides(uint64(item.Sequence)) {
			continue
		}
		in, ok := item.Data.(inbox.Input)
		before.observeTask(item, in)
		if item.Kind == sessionstore.ItemModelResponse {
			pending = nil
		}
		if ok && in.Kind == inbox.InputDeveloper {
			idle := idleClear(items, i, string(in.ID))
			if idle {
				// An idle clear intentionally discarded all earlier input.
				// A later live clear must respect the same boundary.
				before.unanswered, before.anchor = 0, ""
			}
			if id != "" && string(in.ID) == id {
				if !idle && before.unanswered == 0 {
					before.anchor = before.stable
				}
				pending = &liveClear{before: before, idle: idle}
			}
		}
		before.advance(item)
	}
	if before.unanswered == 0 {
		pending = nil
	}

	return pending, before
}

// A matching journaled clear takes precedence over the pending flag.
// A different request supersedes it, even across close and reopen.
func pendingClear(items []sessionstore.Item, cuts compaction.Cuts, records []compaction.Record, opts engine.Options) (string, bool) {
	// This receipt also exists without a developer marker. A later
	// uncommitted marker still needs recovery if the sidecar is stale.
	if opts.ClearID != "" && slices.ContainsFunc(records, func(r compaction.Record) bool { return r.ClearID == opts.ClearID }) {
		if opts.ClearApplied != nil {
			opts.ClearApplied(opts.ClearID)
		}
		opts.ClearID, opts.Clear = "", false
	}
	id, answered := latestClear(items, cuts, opts.ClearID != "")
	if id == "" || opts.ClearID != "" && opts.ClearID != clearRequestID(id) {
		return "", opts.Clear
	}
	if !answered && !slices.ContainsFunc(records, func(rec compaction.Record) bool { return rec.ClearBaseline == id }) {
		return id, true
	}
	if opts.ClearID == "" {
		return "", opts.Clear
	}
	// The engine can commit before the session saves the acknowledgement.
	if opts.ClearApplied != nil {
		opts.ClearApplied(opts.ClearID)
	}

	return "", false
}

// A later turn already answered with the clear in force. Losing the
// compaction file must not erase newer turns. Only a pending request
// with an ID needs to check even an answered marker.
func latestClear(items []sessionstore.Item, cuts compaction.Cuts, checkAnswered bool) (string, bool) {
	var response, answered bool
	for _, item := range slices.Backward(items) {
		if cuts.Hides(uint64(item.Sequence)) {
			continue
		}
		switch item.Kind {
		case sessionstore.ItemModelResponse:
			response = true
		case sessionstore.ItemTurn:
			if response && !checkAnswered {
				return "", false
			}
			answered = response
		}
		in, ok := item.Data.(inbox.Input)
		if ok && in.Kind == inbox.InputDeveloper && strings.HasPrefix(string(in.ID), preparedID+clearBaseline) {
			return string(in.ID), answered
		}
	}

	return "", false
}
