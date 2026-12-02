package embedded

import (
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/viktordanov/uah/internal/engine"
)

// The OpenAI Responses API says, in a response's
// response.completed.input_transformations, which items of the request's
// input it changed before the model read them. On gpt-6.2-astra an edit
// before a reasoning item (an output stubbed in place) removes every later
// reasoning item, reason prefix_mismatch: the model then works without its
// earlier thinking, and nothing else says so (experiment E1 in
// docs/design/compaction-strategies.md). So every change is logged, and a
// turn request reports InputTransformed for a reason that points to a uah
// bug, once per run for each reason. A reason the model's design gives
// (routineReasons) is only logged.

// inputTransformation is one change to the request's input.
type inputTransformation struct {
	Type   string `json:"type"`
	ID     string `json:"id"`
	Action string `json:"action"`
	Reason string `json:"reason"`
}

// removedAction is the action of an item the provider left out.
const removedAction = "removed"

// routineReasons are the reasons the model's design gives, which are only
// logged: models before GPT-5.6 drop the reasoning of earlier turns with
// turn_boundary (OpenAI's reasoning guide). Every other reason, such as
// prefix_mismatch and any reason uah does not know, means uah changed
// what the provider had seen, so the user is warned.
var routineReasons = map[string]bool{"turn_boundary": true}

// inputChanges groups the changes by type, action and reason, in the
// order they first appear, and counts the removed items.
func inputChanges(ts []inputTransformation) ([]engine.InputChange, int) {
	var out []engine.InputChange
	at := map[engine.InputChange]int{}
	removed := 0
	for _, t := range ts {
		key := engine.InputChange{Type: t.Type, Action: t.Action, Reason: t.Reason}
		i, ok := at[key]
		if !ok {
			i = len(out)
			at[key] = i
			out = append(out, key)
		}
		out[i].Count++
		if t.Action == removedAction {
			removed++
		}
	}

	return out, removed
}

// inputChangedLocked logs a response's input changes and, for a turn
// request, reports the changes whose reason is not routine and was not
// reported yet in this run: a stubbed output removes the same reasoning on
// every later request, which the user needs to hear once. It holds c.mu.
func (c *modelCall) inputChangedLocked(model string, ts []inputTransformation) {
	changes, removed := inputChanges(ts)
	if len(changes) == 0 {
		return
	}
	var warn []engine.InputChange
	faults := false
	for _, ch := range changes {
		if routineReasons[ch.Reason] {
			continue
		}
		faults = true
		if c.kind == kindTurn && c.warned != nil {
			if _, seen := c.warned.LoadOrStore(ch.Reason, true); !seen || slices.ContainsFunc(warn, func(w engine.InputChange) bool { return w.Reason == ch.Reason }) {
				warn = append(warn, ch)
			}
		}
	}
	if c.logger != nil {
		level := slog.LevelInfo
		if faults {
			level = slog.LevelWarn
		}
		parts := make([]string, 0, len(changes))
		for _, ch := range changes {
			parts = append(parts, fmt.Sprintf("%s %s %s: %d", ch.Type, ch.Action, ch.Reason, ch.Count))
		}
		c.logger.LogAttrs(c.ctx, level, "the provider changed the request's input",
			slog.String("kind", c.kind),
			slog.String("model", model),
			slog.Int("removed", removed),
			slog.String("changes", strings.Join(parts, "; ")))
	}
	if len(warn) > 0 {
		n := 0
		for _, ch := range warn {
			if ch.Action == removedAction {
				n += ch.Count
			}
		}
		c.pushLocked(engine.InputTransformed{At: time.Now(), Model: model, Removed: n, Changes: warn})
	}
}
