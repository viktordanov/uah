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
	if !c.makeRoom(e.cost) {
		return
	}
	e.elem = c.order.PushFront(key)
	c.entries[key] = e
	c.layoutBytes += e.cost
}

// makeRoom charges the shared Markdown cache after a draw, even when
// the item itself is live or too large to keep. Evict hidden layouts
// first, preserving the visible transcript's most recently used lines.
func (c *Cache) makeRoom(cost int) bool {
	room := maxLayoutBytes - c.styles.markdown.CachedBytes()
	fits := cost <= room
	if fits {
		room -= cost
	}
	other := c.view
	if c.parent != nil {
		other = c.parent
	}
	if other != nil {
		other.trim(max(0, room-c.layoutBytes))
		room -= other.layoutBytes
	}
	c.trim(room)

	return fits
}

func (c *Cache) trim(limit int) {
	for c.layoutBytes > limit {
		victim, _ := c.order.Back().Value.(string)
		c.forget(victim, c.entries[victim])
	}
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

// An estimate never supplies an exact row count. Measured items retain
// their own height and the edge information needed to recompute the gap
// when a neighbor changes or an earlier page is inserted.
type itemHeight struct {
	version, rows                               int
	measured, firstBlank, lastBlank, apart, gap bool
}

func (h itemHeight) total() int {
	if h.gap {
		return h.rows + 1
	}

	return h.rows
}

func (c *Cache) layoutFor(s *state.State, width int) layoutKey {
	return layoutKey{s.SessionID, width, c.styles.linkGen, c.styles.graphics.Gen, s.Details, s.ShowReasoning}
}

// Row counts are independent of the styled-line LRU. A width or mode
// change makes them estimates again until the corresponding item is seen.
func (c *Cache) prepareLayout(s *state.State, width int) {
	key := c.layoutFor(s, width)
	replaced, complete := s.ItemEdits(&c.itemCursor, c.tail.invalidate)
	cut := replaced || len(s.Items) < c.itemCount
	c.itemCount = len(s.Items)
	if !complete || cut || c.layout != key {
		c.tail = tailCache{}
	}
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

func (c *Cache) canMeasure(s *state.State, it *state.Item, width int) bool {
	return c.heights != nil && c.layout == c.layoutFor(s, width) && !it.Live() && (s.Backtrack == nil || s.Backtrack.Key != it.Key)
}

// Resolving an assistant's file links adds zero-width escape sequences.
// Other presentation changes (notably image rows) can change the height.
func heightVersion(it *state.Item) int {
	if it.Kind == state.KindAssistant {
		return it.ActivityVersion()
	}

	return it.Version
}

func (c *Cache) measured(s *state.State, i, width int) (itemHeight, bool) {
	it := &s.Items[i]
	h := c.heights[it.Key]

	return h, h.measured && h.version == heightVersion(it) && c.canMeasure(s, it, width)
}

func (c *Cache) measure(s *state.State, i, width int, lines []string) itemHeight {
	it := &s.Items[i]
	h := itemHeight{version: heightVersion(it), rows: len(lines), measured: true}
	if h.rows > 0 {
		h.firstBlank, h.lastBlank, h.apart = lines[0] == "", lines[h.rows-1] == "", apart(it, lines)
	}
	if c.canMeasure(s, it, width) {
		c.recordHeight(s, i, h)
	}

	return h
}

// A layout can refine an estimate without an item edit. Keep a distant
// block in sync when a search, copy or scroll measures one of its rows.
func (c *Cache) recordHeight(s *state.State, i int, h itemHeight) {
	key := s.Items[i].Key
	if old, ok := c.heights[key]; !ok || old.version != h.version || old.total() != h.total() {
		c.tail.invalidate(s.ItemOffset(i))
	}
	c.heights[key] = h
}

// exactHeight formats only unknown or live items. Spacing can change
// independently of the measured item's own version.
func (v *viewport) exactHeight(i int) int {
	h, ok := v.c.measured(v.s, i, v.w)
	if !ok {
		return len(v.lines(i))
	}
	if gap := v.c.spaced(v.s, i, v.w, h); gap != h.gap {
		h.gap = gap
		v.c.recordHeight(v.s, i, h)
	}

	return h.total()
}

// height counts rows without formatting off-screen Markdown or diffs.
// The estimate is used only for the reported distance and large absolute
// jumps. A pinned row, selection and local scroll steps use actual lines.
func (v *viewport) height(i int) int {
	it := &v.s.Items[i]
	if h, ok := v.c.heights[it.Key]; ok && h.version == heightVersion(it) && !it.Live() {
		return h.total()
	}
	n := v.estimate(it)
	// Avoid rescanning long unseen messages on each streaming frame.
	if len(it.Text) >= 1024 && !it.Live() {
		v.c.heights[it.Key] = itemHeight{version: heightVersion(it), rows: n}
	}

	return n
}

// transcriptVisible determines whether an item has a row in this mode.
// Use the same rule for estimates and activity so learning an exact height
// cannot be mistaken for an entry appearing or disappearing.
func transcriptVisible(s *state.State, it *state.Item) bool {
	switch it.Kind {
	case state.KindRun, state.KindTurn:
		return s.Details
	case state.KindFinish:
		return !s.Details
	case state.KindContext:
		return it.Context != nil && it.Context.Window > 0
	case state.KindReview:
		return it.Review != nil
	case state.KindReasoning:
		return s.ShowReasoning
	case state.KindNotice:
		return s.Details || it.Level != state.LevelDebug
	case state.KindTool:
		return s.Details || it.MergedInto == "" || len(it.Diff) > 0
	case state.KindAgent:
		return s.Details || it.Detail != engine.AgentRunning
	}

	return true
}

func (v *viewport) estimate(it *state.Item) int {
	if !transcriptVisible(v.s, it) {
		return 0
	}
	if it.Kind == state.KindFinish {
		return 2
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
