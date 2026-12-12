package agents

import (
	"encoding/json"
	"slices"
	"unicode/utf8"

	"github.com/viktordanov/uah-core/harness/operation"

	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/engine"
)

// resultBudget bounds the unescaped messages before measuring the
// complete wait result against the runner's limit.
const resultBudget = 36_000

// factsBudget leaves room under the remote job cap for status keys,
// JSON framing and the parent's wait result. Keep whole records, newest
// first when needed. A partial command cannot prove a successful rerun.
const factsBudget = 2_500

func boundFacts(facts []compaction.Outcome, budget int) []compaction.Outcome {
	var kept []compaction.Outcome
	for _, fact := range slices.Backward(facts) {
		b, err := json.Marshal(fact)
		if err != nil || len(b)+1 > budget {
			continue
		}
		kept = append(kept, fact)
		budget -= len(b) + 1
	}
	slices.Reverse(kept)

	return kept
}

// Status is a child's state; Message is a completed child's final answer
// or an errored child's error.
type Status struct {
	State    string
	Message  string
	outcomes []compaction.Outcome
}

// Final reports whether the child has stopped working: wait returns it.
// An interrupted child is final here, unlike in Codex, because nothing
// but the parent's send_input starts it again.
func (s Status) Final() bool {
	return s.State != engine.AgentRunning && s.State != engine.AgentPendingInit
}

// MarshalJSON encodes the status as Codex's AgentStatus: a string, or
// {"completed": message} (null without one) and {"errored": message}.
func (s Status) MarshalJSON() ([]byte, error) {
	var v any = s.State
	switch s.State {
	case engine.AgentCompleted:
		var message *string
		if s.Message != "" {
			message = &s.Message
		}
		v = map[string]*string{"completed": message}
	case engine.AgentErrored:
		v = map[string]string{"errored": s.Message}
	}

	return json.Marshal(v) // plain values
}

// toldNote stands for a final answer the parent already got in the
// child's notification.
const toldNote = "(its final answer is in the <subagent_notification> you already got)"

// reported is the status a wait returns: a completed child whose
// notification already went into the parent's live run is reported without
// its answer again. It holds m.mu.
func (c *child) reported() Status {
	s := c.status
	if c.notified != c.gen {
		s.outcomes = slices.Clone(c.outcomes)
	}
	// unhold records that a wait consumed the status, not that every
	// fact fit in its response. A retry can recover a partial result.
	// The parent ledger deduplicates receipts by job ID.
	if c.told == c.gen {
		s.outcomes = nil
	}
	if !c.review && c.told > 0 && c.told == c.gen && s.State == engine.AgentCompleted && s.Message != "" {
		s.Message = toldNote
	}

	return s
}

// shareFacts visits the newest record of each child first, in stable
// ID order, then each preceding record. A short or empty status leaves
// room for another child's facts. Keep records intact and restore their
// order before handing them to the parent.
func (res *waitResult) shareFacts(statuses map[string]Status) {
	var ids []string
	for id, status := range statuses {
		if len(status.outcomes) > 0 {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return
	}
	slices.Sort(ids)
	res.Facts = make(map[string][]compaction.Outcome)
	budget := factsBudget
	for depth := 1; len(ids) > 0; depth++ {
		active := ids[:0]
		for _, id := range ids {
			all := statuses[id].outcomes
			if len(all) > depth {
				active = append(active, id)
			}
			fact := all[len(all)-depth]
			b, err := json.Marshal(fact)
			if err != nil || len(b)+1 > budget {
				res.Note = "Some tool facts did not fit. Request fewer agent IDs to see their facts."
				continue
			}
			res.Facts[id] = append(res.Facts[id], fact)
			budget -= len(b) + 1
		}
		ids = active
	}
	for _, facts := range res.Facts {
		slices.Reverse(facts)
	}
}

// fit accounts for escaping, keys, status wrappers and the complete
// facts. Keep the facts intact and shorten the messages when needed.
// The runner counts characters in the encoded result, including escapes.
func (res waitResult) fit(statuses map[string]Status) waitResult {
	for budget := resultBudget; ; budget /= 2 {
		res.Status = bound(statuses, budget)
		data, err := json.Marshal(res)
		if err == nil && utf8.RuneCount(data) <= operation.DefaultMaxOutputLength {
			return res
		}
		if budget == 0 {
			// Even the caller's target IDs alone can exceed the cap.
			return waitResult{Status: map[string]Status{}, Note: "The wait result is too large. Request fewer or shorter agent IDs."}
		}
	}
}

// bound shares the budget among final messages, keeping the head
// and the tail of a long one, as the runner bounds tool output.
func bound(statuses map[string]Status, budget int) map[string]Status {
	if len(statuses) == 0 {
		return statuses
	}
	limit := budget / len(statuses)
	out := make(map[string]Status, len(statuses))
	for id, s := range statuses {
		if limit == 0 {
			s.Message = ""
		} else {
			s.Message, _ = operation.BoundOutput(s.Message, limit)
		}
		out[id] = s
	}

	return out
}
