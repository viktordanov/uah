package render

import (
	"strings"

	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/tui/state"
)

// Bound the retained styled output, including the line slice and an
// allowance for each entry. An oversized item lasts only for this frame.
const maxLayoutBytes = 8 << 20

func (c *Cache) keep(key string, e cacheEntry) {
	if old, ok := c.entries[key]; ok {
		c.forget(key, old)
	}
	e.cost = 192 + len(key) + 16*cap(e.lines)
	for _, line := range e.lines {
		e.cost += len(line)
	}
	if e.cost > maxLayoutBytes {
		return
	}
	for c.layoutBytes+e.cost > maxLayoutBytes {
		victim, _ := c.order.Back().Value.(string)
		c.forget(victim, c.entries[victim])
	}
	e.elem = c.order.PushFront(key)
	c.entries[key] = e
	c.layoutBytes += e.cost
}

func (c *Cache) forget(key string, e cacheEntry) {
	delete(c.entries, key)
	c.order.Remove(e.elem)
	c.layoutBytes -= e.cost
}

type layoutKey struct {
	session            string
	width, links       int
	images             uint64
	details, reasoning bool
}

type itemHeight struct{ version, rows int }

// Row counts are independent of the styled-line LRU. A width or mode
// change makes them estimates again until the corresponding item is seen.
func (c *Cache) prepareLayout(s *state.State, width int) {
	key := layoutKey{s.SessionID, width, c.styles.linkGen, c.styles.graphics.Gen, s.Details, s.ShowReasoning}
	cut := len(s.Items) < c.itemCount
	c.itemCount = len(s.Items)
	if c.layout == key && !cut {
		return
	}
	if cut || c.layout.session != key.session {
		c.entries = map[string]cacheEntry{}
		c.order.Init()
		c.layoutBytes = 0
	}
	c.layout = key
	c.heights = map[string]itemHeight{}
}

// height counts rows without formatting off-screen Markdown or diffs.
// The estimate is used only for the reported distance and large absolute
// jumps. A pinned row, selection and local scroll steps use actual lines.
func (v *viewport) height(i int) int {
	it := &v.s.Items[i]
	if h, ok := v.c.heights[it.Key]; ok && h.version == it.Version && !it.Live() {
		return h.rows
	}
	n := v.estimate(it)
	// Avoid rescanning long unseen messages on each streaming frame.
	if len(it.Text) >= 1024 && !it.Live() {
		v.c.heights[it.Key] = itemHeight{it.Version, n}
	}

	return n
}

func (v *viewport) estimate(it *state.Item) int {
	switch it.Kind {
	case state.KindRun, state.KindTurn:
		if !v.s.Details {
			return 0
		}
	case state.KindFinish:
		if v.s.Details {
			return 0
		}

		return 2
	case state.KindReasoning:
		if !v.s.ShowReasoning {
			return 0
		}
	case state.KindNotice:
		if !v.s.Details && it.Level == state.LevelDebug {
			return 0
		}
	case state.KindAgent:
		if !v.s.Details && it.Detail == engine.AgentRunning {
			return 0
		}
	}
	n := 1 + strings.Count(it.Text, "\n") + len(it.Text)/max(1, v.w-2)
	if it.Kind == state.KindUser {
		n += 3
	}
	if it.Kind == state.KindAssistant && it.Final {
		n++
	}

	return n
}
