package render

import (
	"fmt"
	"strconv"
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
	if it.Kind != state.KindTool {
		return st.memberLines(it, v, w, now) // a routine notice, never a header
	}
	if it.Key != g.First {
		return st.groupedLines(it, w, now)
	}
	arrow := "  ▸ "
	if g.Expanded {
		arrow = "  ▾ "
	}
	edit := g.Edit(&it)
	var line string
	switch {
	case edit:
		line = st.dim.Render(arrow) + st.diffSummary(it.Diff)
	case v.active != nil:
		line = st.inlineCall(arrow, g, *v.active, w, now)
	default:
		line = st.dim.Render(arrow) + st.groupSummary(g, w-ansi.StringWidth(arrow))
	}
	out := []string{ansi.Truncate(line, w, "…")}
	if !g.Expanded {
		return out
	}
	if edit {
		return append(out, st.diffBlock(it.Diff, w, 0)...)
	}

	return append(out, st.groupedLines(it, w, now)...)
}

// groupedLines are a call's rows in an open group: an edit's header and
// the start of its diff, or a call's line and its notes, indented under
// the summary's text rather than its arrow.
func (st *Styles) groupedLines(it state.Item, w int, now time.Time) []string {
	inner := max(w-groupIndent, 8)
	lines := st.compactToolLines(it, inner, now)
	if len(it.Diff) > 0 {
		lines = st.patchLines(it, inner, now, compactDiffLines)
	}
	pad := strings.Repeat(" ", groupIndent)
	for i, l := range lines {
		if l != "" {
			lines[i] = pad + l
		}
	}

	return lines
}

// memberLines are a routine notice's rows in an open group, at the
// column of the calls around it.
func (st *Styles) memberLines(it state.Item, v view, w int, now time.Time) []string {
	v.group, v.active = nil, nil
	lines := st.itemLines(it, max(w-groupIndent, 8), now, v)
	pad := strings.Repeat(" ", groupIndent)
	for i, l := range lines {
		if l != "" {
			lines[i] = pad + l
		}
	}

	return lines
}

// groupIndent is how much further an open group's rows sit than other
// calls: under the summary after "▾ ".
const groupIndent = 2

// completedCalls are the finished calls by kind, in the order each kind
// first appeared. Only commands read "Ran N commands".
func (st *Styles) completedCalls(g *state.ToolGroup) string {
	done := g.Count - g.Active()
	if len(g.Counts) == 1 && g.Counts[0].Label == "command" {
		return st.dim.Render("Ran " + plural(done, "command"))
	}
	var labels []string
	for _, count := range g.Counts {
		if count.Done == 0 {
			continue
		}
		label := st.dim.Render(plural(count.Done, count.Label))
		if count.Label == "edit" {
			label += " " + st.counts(g.Added, g.Removed)
		}
		labels = append(labels, label)
	}

	return strings.Join(labels, st.dim.Render(" · "))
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
	if g.Approved > 0 && showApprovals {
		status = append(status, st.dim.Render(fmt.Sprintf("%d approved", g.Approved)))
	}
	if g.Expanded && g.Active() > 0 {
		status = append(status, st.dim.Render(fmt.Sprintf("%d running", g.Active())))
	}
	sep := st.dim.Render(" · ")
	suffix := strings.Join(status, sep)
	if suffix != "" {
		suffix = sep + suffix
	}
	marks := st.groupMarks(g)
	room -= ansi.StringWidth(marks)
	label := st.completedCalls(g)
	if ansi.StringWidth(label+suffix) > room {
		suffix = "" // the approvals go before the counts that matter
	}
	if ansi.StringWidth(label) > room {
		label = st.dim.Render(plural(done, "call"))
	}
	if ansi.StringWidth(label) > room {
		return strings.TrimPrefix(marks, " ")
	}

	return label + marks + suffix
}

// showApprovals adds a dim count of the approved calls to a group's header.
var showApprovals = true

// groupMarks are a group's failures in the error color and its denials in
// the warning color, as bare numbers right after what it did.
func (st *Styles) groupMarks(g *state.ToolGroup) string {
	var out string
	if g.Failed > 0 {
		out += " " + st.bad.Render(strconv.Itoa(g.Failed))
	}
	if g.Denied > 0 {
		out += " " + st.warn.Render(strconv.Itoa(g.Denied))
	}

	return out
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

	return state.ToggleToolGroup{Key: key, Below: len(c.rows) - 1 - row}, true
}
