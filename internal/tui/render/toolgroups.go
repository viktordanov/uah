package render

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/viktordanov/uah/internal/tui/state"
)

// Jump over a closed group without rendering or measuring the individual
// calls between this row and the summary.
func groupStart(s *state.State, i int) int {
	if g := s.ToolGroup(&s.Items[i]); g != nil && !g.Expanded && g.First != s.Items[i].Key {
		return s.Order(g.First)
	}
	return i
}

func (st *Styles) groupLines(it state.Item, v view, w int, now time.Time) []string {
	g := v.group
	// The ungrouped compact layout joins consecutive skill names. An
	// open group has one row per call, including each of those skills.
	it.Group, it.MergedInto = nil, ""
	if it.Key != g.First {
		return st.compactToolLines(it, w, now)
	}
	// A folded group of calls sits under the update before it, indented
	// past the update's text; an open one and an edit line up with calls.
	arrow := "  ▸ "
	switch {
	case g.Expanded:
		arrow = "  ▾ "
	case len(it.Diff) == 0:
		arrow = "    ▸ "
	}
	var line string
	if len(it.Diff) > 0 {
		line = st.dim.Render(arrow) + st.diffSummary(it.Diff)
	} else if v.active != nil {
		line = st.inlineCall(arrow, g, *v.active, w, now)
	} else {
		line = st.dim.Render(arrow) + st.groupSummary(g, w-ansi.StringWidth(arrow))
	}
	out := []string{ansi.Truncate(line, w, "…")}
	if !g.Expanded {
		return out
	}
	if len(it.Diff) > 0 {
		return append(out, st.diffBlock(it.Diff, w, 0)...)
	}

	return append(out, st.compactToolLines(it, w, now)...)
}

func completedCalls(g *state.ToolGroup) string {
	done := g.Count - g.Active()
	if len(g.Counts) == 1 && g.Counts[0].Label == "command" {
		return "Ran " + plural(done, "command")
	}
	var labels []string
	for _, count := range g.Counts {
		if count.Done > 0 {
			labels = append(labels, plural(count.Done, count.Label))
		}
	}

	return strings.Join(labels, " · ")
}

// Prefer a total to a partial list of categories. Leave room for failures
// and the live call even when the terminal is narrow.
func (st *Styles) groupSummary(g *state.ToolGroup, room int) string {
	done := g.Count - g.Active()
	if done == 0 {
		unit := "call"
		if len(g.Counts) == 1 {
			unit = g.Counts[0].Label
		}

		return st.dim.Render("Running " + plural(g.Count, unit))
	}
	var status []string
	if g.Failed > 0 {
		status = append(status, st.bad.Render(fmt.Sprintf("%d failed", g.Failed)))
	}
	if g.Expanded && g.Active() > 0 {
		status = append(status, st.dim.Render(fmt.Sprintf("%d running", g.Active())))
	}
	sep := st.dim.Render(" · ")
	suffix := strings.Join(status, sep)
	if suffix != "" {
		room -= ansi.StringWidth(sep + suffix)
	}
	label := completedCalls(g)
	if ansi.StringWidth(label) > room {
		label = plural(done, "call")
	}
	if ansi.StringWidth(label) > room {
		return suffix
	}
	if suffix == "" {
		return st.dim.Render(label)
	}

	return st.dim.Render(label) + sep + suffix
}

// Reserve room for the parallel count before shortening the active call.
func (st *Styles) inlineCall(arrow string, g *state.ToolGroup, it state.Item, w int, now time.Time) string {
	var tail string
	if n := g.Active() - 1; n > 0 {
		tail = st.accent.Render(fmt.Sprintf(" +%d", n))
	}
	spinner := st.accent.Render(spin(now) + " ")
	room := w - ansi.StringWidth(arrow+spinner+tail)
	prefix := st.dim.Render(arrow)
	if g.Count > g.Active() {
		if summary := st.groupSummary(g, room-12-3); summary != "" {
			prefix += summary + st.dim.Render(" · ")
			room = w - ansi.StringWidth(prefix+spinner+tail)
		}
	}
	it.Group = nil
	body := st.parts(toolParts(it))
	if it.Verb != "" {
		body = st.accent.Render(it.Verb+" ") + body
	} else if it.Name != state.BashToolName {
		body = st.accent.Render(toolLabel(it.Name)+" ") + body
	}

	return prefix + spinner + ansi.Truncate(body, max(0, room), "…") + tail
}

// ToolGroupAt recognizes the visible header only. Indent, trailing
// whitespace and file links keep their usual mouse behavior.
func (c *Cache) ToolGroupAt(s *state.State, x, y int) (state.ToggleToolGroup, bool) {
	var none state.ToggleToolGroup
	if !s.CanScrollTranscript() || c.OnPill(x, y) {
		return none, false
	}
	row := y - c.top
	if s.ViewShown() {
		if c.view == nil || c.viewGen != s.View.Gen {
			return none, false
		}
		x -= (c.layout.width - c.view.layout.width) / 2
		s, c = s.View.St, c.view
	}
	if x < 2 || row < 0 || row >= len(c.rows) || c.rows[row].Line != 1 {
		return none, false
	}
	key := c.rows[row].Key
	i := s.Order(key)
	if i < 0 {
		return none, false
	}
	g := s.ToolGroup(&s.Items[i])
	if g == nil || g.First != key || x >= ansi.StringWidth(c.window[row]) {
		return none, false
	}
	if _, link := linkAtCell(c.window[row], x); link {
		return none, false
	}
	below := len(c.rows) - 1 - row
	if !g.Expanded && len(s.Items[i].Diff) > 0 {
		// At the bottom a stationary header would reveal no content. Let
		// it rise enough for the start of the diff to come into view.
		show := min(5, max(1, len(c.rows)/3))
		below = max(below, show)
	}

	return state.ToggleToolGroup{Key: key, Below: below}, true
}
