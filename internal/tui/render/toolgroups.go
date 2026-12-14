package render

import (
	"fmt"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/viktordanov/uah/internal/mcp"
	"github.com/viktordanov/uah/internal/tui/state"
)

// Jump over a closed group without rendering or measuring the individual
// commands between this row and the summary.
func groupStart(s *state.State, i int) int {
	if g := s.ToolGroup(&s.Items[i]); g != nil && !g.Expanded && g.First != s.Items[i].Key {
		return s.Order(g.First)
	}
	return i
}

func (st *Styles) groupLines(it state.Item, v view, w int, now time.Time) []string {
	g := v.group
	arrow := "  ▶ "
	if g.Expanded {
		arrow = "  ▼ "
	}
	var line string
	if len(it.Diff) > 0 {
		line = st.dim.Render(arrow) + st.diffSummary(it.Diff)
	} else if v.active != nil {
		line = st.inlineCommand(arrow, g, *v.active, w, now)
	} else {
		line = st.dim.Render(arrow + commandCount(g, it.Name))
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

func groupedCalls(n int, name string) string {
	if name == mcp.ComputerTool {
		return plural(n, "desktop action")
	}

	return plural(n, "command")
}

func commandCount(g *state.ToolGroup, name string) string {
	done := g.Count - g.Active()
	if done == 0 {
		return "Running " + groupedCalls(g.Count, name)
	}
	label := "Ran " + groupedCalls(done, name)
	if g.Active() > 0 {
		label += fmt.Sprintf(" · %d running", g.Active())
	}

	return label
}

// Reserve room for the parallel count before shortening the command.
// In a narrow window the current action takes priority over past work.
func (st *Styles) inlineCommand(arrow string, g *state.ToolGroup, it state.Item, w int, now time.Time) string {
	var tail string
	if n := g.Active() - 1; n > 0 {
		tail = st.accent.Render(fmt.Sprintf(" +%d", n))
	}
	spinner := st.accent.Render(spin(now) + " ")
	room := w - ansi.StringWidth(arrow+spinner+tail)
	if done := g.Count - g.Active(); done > 0 {
		label := "Ran " + groupedCalls(done, it.Name) + " · "
		if width := ansi.StringWidth(label); room-width >= 12 {
			arrow += label
			room -= width
		}
	}
	body := st.parts(toolParts(it))
	if it.Verb != "" {
		body = st.accent.Render(it.Verb+" ") + body
	}

	return st.dim.Render(arrow) + spinner + ansi.Truncate(body, max(0, room), "…") + tail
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
	if !g.Expanded {
		// At the bottom a stationary header would reveal no content. Let
		// it rise enough for the start of the group to come into view.
		show := min(5, max(1, len(c.rows)/3))
		if g.Active() > 0 {
			// Let all the parallel rows come into view when they fit.
			show = min(g.Count, max(1, len(c.rows)-1))
		} else if len(s.Items[i].Diff) == 0 {
			show = min(show, g.Count)
		}
		below = max(below, show)
	}

	return state.ToggleToolGroup{Key: key, Below: below}, true
}
