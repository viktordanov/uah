package embedded

import (
	"fmt"
	"log/slog"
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
// turn request whose removals are new or grew reports InputTransformed.

// inputTransformation is one change to the request's input.
type inputTransformation struct {
	Type   string `json:"type"`
	ID     string `json:"id"`
	Action string `json:"action"`
	Reason string `json:"reason"`
}

// removedAction is the action of an item the provider left out.
const removedAction = "removed"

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
// request, reports them when the items removed are more than the last
// turn request's: a stubbed output keeps removing the same reasoning on
// every later request, which the user needs to hear once. It holds c.mu.
func (c *modelCall) inputChangedLocked(model string, ts []inputTransformation) {
	changes, removed := inputChanges(ts)
	last := int64(0)
	if c.kind == kindTurn && c.removed != nil {
		last = c.removed.Swap(int64(removed))
	}
	if len(changes) == 0 {
		return
	}
	if c.logger != nil {
		level := slog.LevelInfo
		if removed > 0 {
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
	if c.kind == kindTurn && int64(removed) > last {
		c.pushLocked(engine.InputTransformed{At: time.Now(), Model: model, Removed: removed, Changes: changes})
	}
}
