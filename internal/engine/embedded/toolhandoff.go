package embedded

import (
	"encoding/json"
	"maps"
	"slices"

	"github.com/viktordanov/uah-core/harness/operation"
	"github.com/viktordanov/uah-core/harness/sessionstore"

	"github.com/viktordanov/uah/internal/compaction"
)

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
	// The close already succeeded. Its result describes the previous
	// status, which may contain a truncated final answer.
	if plan.Tool == "close_agent" {
		var args struct {
			Target string `json:"target"`
		}
		if json.Unmarshal(plan.Arguments, &args) == nil && args.Target != "" {
			start.Closed = args.Target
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
	case "wait_agent", "wait":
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
