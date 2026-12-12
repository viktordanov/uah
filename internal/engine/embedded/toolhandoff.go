package embedded

import (
	"cmp"
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"github.com/viktordanov/uagent/core"
	"github.com/viktordanov/uah-core/harness/inbox"
	"github.com/viktordanov/uah-core/harness/operation"
	"github.com/viktordanov/uah-core/harness/session"
	"github.com/viktordanov/uah-core/harness/sessionstore"

	"github.com/viktordanov/uah/internal/compaction"
	uahsession "github.com/viktordanov/uah/internal/session"
)

// The inbox deduplicates external IDs, but openStore writes early inputs
// directly. Reuse an injected wake that a failed startup already saved.
// The original item gives the observer the same ID and puts that receipt
// on the new side of seedBefore. User text never identifies a retry.
func retryWakes(ctx context.Context, store sessionstore.Store, id session.ID, saved []inbox.ID, messages []core.UserInput) ([]sessionstore.Item, []core.UserInput, error) {
	wanted := requestedWakes(messages)
	if len(wanted) == 0 || !slices.ContainsFunc(saved, func(id inbox.ID) bool { return wanted[id] != "" }) {
		return nil, messages, nil
	}
	// Only the exceptional retry path needs the rewind-filtered log
	// before appending. The normal startup still reads it once.
	items, err := allItems(ctx, store, id)
	if err != nil {
		return nil, nil, err
	}
	found := matchingWakes(startupInputs(items), wanted)
	retry := slices.SortedFunc(maps.Values(found), func(a, b sessionstore.Item) int { return cmp.Compare(a.Sequence, b.Sequence) })
	remaining := slices.DeleteFunc(slices.Clone(messages), func(m core.UserInput) bool {
		_, ok := found[inbox.ID(m.ID)]
		return ok
	})

	return retry, remaining, nil
}

func requestedWakes(messages []core.UserInput) map[inbox.ID]string {
	wanted := map[inbox.ID]string{}
	for _, m := range messages {
		if !strings.HasPrefix(m.ID, uahsession.InjectedIDPrefix) {
			continue
		}
		id := inbox.ID(m.ID)
		if _, repeat := wanted[id]; repeat || m.Role == core.RoleDeveloper || !isToolNote(m.Text) {
			wanted[id] = "" // never suppress an ambiguous current input
			continue
		}
		wanted[id] = m.Text
	}

	return wanted
}

// Earlier failures may have recorded the same ID repeatedly. Borrow the
// first copy only when every occurrence agrees on its origin and text.
func matchingWakes(items []sessionstore.Item, wanted map[inbox.ID]string) map[inbox.ID]sessionstore.Item {
	found := map[inbox.ID]sessionstore.Item{}
	for _, item := range items {
		in, ok := item.Data.(inbox.Input)
		if !ok || wanted[in.ID] == "" {
			continue
		}
		var text string
		if in.Kind != inbox.InputExternal || json.Unmarshal(in.Payload, &text) != nil || text != wanted[in.ID] {
			delete(wanted, in.ID)
			delete(found, in.ID)
			continue
		}
		if _, ok := found[in.ID]; !ok {
			found[in.ID] = item
		}
	}

	return found
}

// recordInputs starts each batch with UpdateSettings. Once the coordinator
// starts it records StopWhenIdle or begins a turn. Never borrow inputs
// across that boundary, even if an old ID appears again.
func startupInputs(items []sessionstore.Item) []sessionstore.Item {
	start := len(items)
	for i, item := range slices.Backward(items) {
		in, ok := item.Data.(inbox.Input)
		if !ok {
			break
		}
		if in.Kind == inbox.InputControl {
			c, err := in.DecodeControlMessage()
			if err != nil || c.Mode != inbox.UpdateSettings {
				break
			}
			start = i
		}
	}

	return items[start:]
}

// openStore can persist a run's inputs before lastUsage reads the log.
// A notification that woke this run is new even if its job started in
// a previous run. A deferred inbox has no early inputs at all.
func (h *toolHistory) seedBefore(early []sessionstore.Item) {
	h.seeded = len(h.events)
	if len(early) == 0 {
		return
	}
	first := uint64(early[0].Sequence)
	for h.seeded > 0 && h.events[h.seeded-1].Sequence >= first {
		h.seeded--
	}
}

// handoff excludes the fork's inherited history. A later wait for a
// previously started job still counts as a new terminal event.
func (h *toolHistory) handoff() []compaction.Outcome {
	h.mu.Lock()
	defer h.mu.Unlock()
	var outcomes []compaction.Outcome
	seeded := 0
	seen := map[string]bool{}
	for i, event := range h.events {
		start, ok := h.resolved(event)
		if !ok || seen[start.JobID] {
			continue
		}
		seen[start.JobID] = true
		outcomes = append(outcomes, start.Outcome)
		if i < h.seeded {
			seeded++
		}
	}

	return compaction.Handoff(outcomes, seeded)
}

func (h *toolHistory) agentResult(start toolStart, st operation.RemoteJobState) {
	var plan agentPlan
	if json.Unmarshal(st.Plan.Data, &plan) != nil || (plan.CallID != "" && plan.CallID != start.CallID) {
		return
	}
	// The operation succeeded. A long status may be truncated, but
	// the plan still identifies the agent that was closed or reopened.
	switch plan.Tool {
	case "close_agent":
		var args struct {
			Target string `json:"target"`
		}
		if json.Unmarshal(plan.Arguments, &args) != nil || args.Target == "" {
			return
		}
		start.Closed = args.Target
		h.events = append(h.events, toolEvent{toolStart: start})
	case "resume_agent":
		var args struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(plan.Arguments, &args) == nil && strings.TrimSpace(args.ID) != "" {
			start.AgentID = strings.TrimSpace(args.ID)
			h.events = append(h.events, toolEvent{toolStart: start})
		}

		return
	}
	if st.ResultTruncated {
		return
	}
	var result struct {
		AgentID  string                          `json:"agent_id"`
		Nickname string                          `json:"nickname"`
		Facts    map[string][]compaction.Outcome `json:"tool_facts"`
	}
	if json.Unmarshal([]byte(st.TerminalResult), &result) != nil {
		return
	}
	switch plan.Tool {
	case "spawn_agent":
		start.AgentID, start.Nickname = result.AgentID, result.Nickname
	case "wait_agent", "wait", "close_agent":
		h.childResults(start, result.Facts)

		return
	default:
		return
	}
	h.events = append(h.events, toolEvent{toolStart: start})
}

// childResults anchors the handoff at its receipt in the parent's
// history. A wait and a notification can carry the same child job.
func (h *toolHistory) childResults(at toolStart, facts map[string][]compaction.Outcome) {
	for _, id := range slices.Sorted(maps.Keys(facts)) {
		for _, o := range facts[id] {
			if id == "" || o.JobID == "" || o.CallID == "" || (o.Exit == nil && len(o.Edits) == 0) {
				continue
			}
			if o.Exit != nil && *o.Exit == 0 && o.Resolves == "" {
				continue
			}
			// The coordinator gives each operation a UUID. Keep it
			// unchanged through every fork and handoff: a child can
			// resolve a job it inherited from the parent itself.
			o.Started, o.Sequence = at.Sequence, at.Sequence
			o.FromChild = true
			h.events = append(h.events, toolEvent{toolStart: anchored(at.at, o)})
		}
	}
}
