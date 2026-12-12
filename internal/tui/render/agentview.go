package render

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"github.com/viktordanov/uah/internal/tui/state"
)

// The agent view's frame: a 1-cell accent border on all four sides of the
// screen, and under its top edge the band, `AGENT VIEW · Ada` on the
// accent, with the keys that leave the view at its right end. The content
// inside is drawn at the inner size, so nothing it draws runs into the
// frame. Narrower than frameMinWidth (or lower than frameMinHeight), only
// the band shows, on the screen's first row.
const (
	frameMinWidth  = 40
	frameMinHeight = 8
	// bandGap is the least space between the band's path and its keys.
	bandGap = 2
)

// FrameInset is how many cells the agent view's frame takes on each side
// of a w×h screen: 1 while the agent view shows framed, else 0. The shell
// narrows the composer and moves its cursor by it.
func FrameInset(s state.State, w, h int) int {
	if s.ViewShown() && w >= frameMinWidth && h >= frameMinHeight {
		return 1
	}

	return 0
}

// agentScreen draws a subagent's transcript, as the session's own is
// drawn, inside the frame and under the band. The agent's items have a
// cache of their own, since their keys are the agent's.
func agentScreen(s state.State, c *Cache, f Frame) (string, int) {
	v := s.View
	if c.view == nil || c.viewID != v.ID || c.viewGen != v.Gen {
		c.view, c.viewID, c.viewGen = &Cache{parent: c, styles: c.styles, entries: map[string]cacheEntry{}, maxScroll: -1}, v.ID, v.Gen
	}
	inset := FrameInset(s, f.Width, f.Height)
	inner := f
	inner.Width = f.Width - 2*inset
	inner.Height = max(f.Height-1-2*inset, 1) // the band, and the frame's top and bottom edges
	inner.nested = true
	st := *v.St
	st.History = s.History                                     // the composer and its ctrl+r search are the session's
	st.Attached, st.Graphics = s.Attached, s.Graphics.Thumbs() // and so are the draft's images and their thumbnails
	st.FileLinks, st.Host = s.FileLinks, s.Host
	if s.AskerShown() { // the agent's question, over its transcript (ctrl+o)
		st.Questions = s.Questions
	}
	out, row := screen(st, c.view, inner)
	top := 1 + inset // the band, under the frame's top edge
	c.maxScroll, c.bottom, c.scrolled = c.view.maxScroll, c.view.bottom, c.view.scrolled
	c.pastTop, c.anchorTail = c.view.pastTop, c.view.anchorTail
	c.pill, c.top = c.view.pill, c.view.top+top // the agent view takes no selection
	if c.pill.row >= 0 {
		c.pill.from, c.pill.to = c.pill.from+inset, c.pill.to+inset
	}
	if row >= 0 {
		row += top
	}
	band := c.styles.viewBand([]string{v.Nickname}, viewKeys(s), inner.Width)
	if inset == 0 {
		return band + "\n" + out, row
	}

	return strings.Join(c.styles.frame(band, strings.Split(out, "\n"), f.Width, inner.Height), "\n"), row
}

// frame draws the border around the band and the content's lines, each cut
// and padded to the inner width w-2, the content to exactly h rows.
func (st *Styles) frame(band string, lines []string, w, h int) []string {
	iw := w - 2
	side := st.tool.Render("│")
	out := make([]string, 0, h+3)
	out = append(out, st.tool.Render("╭"+strings.Repeat("─", iw)+"╮"), side+band+side)
	for i := range h {
		var l string
		if i < len(lines) {
			l = ansi.Truncate(lines[i], iw, "")
		}
		// A reset before the right edge, so no style of the line reaches it.
		out = append(out, side+l+"\x1b[m"+strings.Repeat(" ", iw-ansi.StringWidth(l))+side)
	}

	return append(out, st.tool.Render("╰"+strings.Repeat("─", iw)+"╯"))
}

// viewBand is the agent view's band, w cells wide on the accent: `AGENT
// VIEW · Ada › Rex`, the nicknames from the main agent's child down to the
// viewed agent, and the keys at the right end, the most needed first. Too
// narrow, the keys go from the last, then the path keeps its last name,
// then the words are cut.
func (st *Styles) viewBand(path, keys []string, w int) string {
	if w <= 0 {
		return ""
	}
	label := func(names []string) string { return " AGENT VIEW · " + strings.Join(names, " › ") }
	left := label(path)
	right := ""
	for n := len(keys); n > 0; n-- {
		if r := strings.Join(keys[:n], " · ") + " "; ansi.StringWidth(left)+bandGap+ansi.StringWidth(r) <= w {
			right = r

			break
		}
	}
	if right == "" {
		if len(path) > 1 && ansi.StringWidth(left)+1 > w {
			left = label(path[len(path)-1:])
		}
		left = ansi.Truncate(left, w, "…")
	}
	gap := strings.Repeat(" ", max(w-ansi.StringWidth(left)-ansi.StringWidth(right), 0))

	return st.header.Bold(true).Render(left + gap + right)
}

// viewKeys are the keys that leave the agent view, as they work in it now:
// ctrl+o back to the main agent in any view; in a view opened with /agents
// or alt+arrows, alt+← and alt+→ also step through the agents, and esc esc
// interrupts the agent while it works.
func viewKeys(s state.State) []string {
	keys := []string{"ctrl+o back to main"}
	if s.AskerShown() {
		return keys
	}
	keys = append(keys, "alt+← alt+→ switch agents")
	if st := s.View.St; st.Live != nil || st.Busy {
		keys = append(keys, "esc esc interrupts")
	}

	return keys
}

// agentsLine is the main view's breadcrumb while subagents work, on the
// terminal's own background, with a blank row above and below:
// `  main  ›  Ada 1m 12s  ·  Rex asks you`, indented as the tool lines.
// main, the marks, and the times are dim, the nicknames in the terminal's
// own color, and ` asks you` in the accent for an agent whose questions
// wait. The hints are dim, two columns in from the right end: `ctrl+o`
// while ctrl+o opens the agent that asks, then `alt+← alt+→ agents`, which
// open the first and the last agent's view, while those keys would: no
// panel takes them, and draft, the composer's text, is empty. They give
// way, the last first, before any agent does; the agents that do not fit
// are counted as `+3`. None, and no blank rows, while no subagent works.
func (st *Styles) agentsLine(s state.State, w int, draft string) []string {
	entries := agentEntries(s)
	if len(entries) == 0 || w <= 0 {
		return nil
	}
	var hints []string
	if q, ok := s.PendingQuestions(); ok && q.AgentID != "" && len(s.Approvals) == 0 {
		hints = append(hints, "ctrl+o") // it opens the agent that asks
	}
	if s.AgentsRunning() && s.AgentKeysFree(draft) {
		hints = append(hints, "alt+← alt+→ agents")
	}
	// The hints give way before any agent: the last first.
	for n := len(hints); ; n-- {
		if line, all := st.crumbs(entries, strings.Join(hints[:n], " · "), w); all || n == 0 {
			return []string{"", ansi.Truncate(line, w, "…"), ""}
		}
	}
}

// crumbs lays out the agents line w cells wide with right at its right end,
// two columns in; all says every agent fit, none counted as `+N`.
func (st *Styles) crumbs(entries []agentEntry, right string, w int) (line string, all bool) {
	const (
		indent = "  "
		lead   = "main  ›  "
		sep    = "  ·  "
		margin = 2 // after the hints
	)
	room := w
	if right != "" {
		room -= 2 + ansi.StringWidth(right) + margin
	}
	var b strings.Builder
	b.WriteString(indent + st.dim.Render(lead))
	used := len(indent) + ansi.StringWidth(lead)
	all = true
	for i, e := range entries {
		gap := ""
		if i > 0 {
			gap = sep
		}
		need := ansi.StringWidth(gap + e.name + e.rest)
		if left := len(entries) - i - 1; left > 0 {
			need += len(sep) + len(fmt.Sprint("+", left))
		}
		if used+need > room {
			more := fmt.Sprint("+", len(entries)-i)
			b.WriteString(st.dim.Render(gap + more))
			used += ansi.StringWidth(gap + more)
			all = false

			break
		}
		rest := st.dim
		if e.asks {
			rest = st.tool
		}
		b.WriteString(st.dim.Render(gap) + e.name + rest.Render(e.rest))
		used += ansi.StringWidth(gap + e.name + e.rest)
	}
	line = b.String()
	if right != "" {
		line += strings.Repeat(" ", max(w-used-ansi.StringWidth(right)-margin, 1)) + st.dim.Render(right) + strings.Repeat(" ", margin)
	}

	return line, all
}

// agentEntry is one agent on the agents line: its nickname, then its
// time or ` asks you`; asks marks one whose questions wait.
type agentEntry struct {
	name, rest string
	asks       bool
}

// agentEntries are the agents line's entries, in the order the agents
// started: `Rex asks you` for one whose questions wait (the nickname of the
// one that asks), else `Ada 1m 12s` for one that works.
func agentEntries(s state.State) []agentEntry {
	asking := map[string]string{} // by the main agent's child: the nickname that asks
	for _, q := range s.Questions {
		if q.AgentID != "" && !q.Sent && asking[q.AgentID] == "" && len(q.AgentPath) > 0 {
			asking[q.AgentID] = q.AgentPath[len(q.AgentPath)-1]
		}
	}
	var entries []agentEntry
	for _, it := range s.Agents() {
		switch name, ok := asking[it.Text]; {
		case ok:
			entries = append(entries, agentEntry{name, " asks you", true})
		case s.AgentLive(it):
			entries = append(entries, agentEntry{state.Nickname(it), " " + elapsed(s.Now.Sub(it.Started)), false})
		}
	}

	return entries
}
