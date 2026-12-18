package render

import (
	"strings"

	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/internal/tui/state"
)

// transcriptLines includes any leading blank in the item's lines so the
// backtrack fade and text selection map it like the other rows.
func (c *Cache) transcriptLines(s *state.State, i, w int) []string {
	return withBlank(c.spacedLines(s, i, w))
}

// firstPosition is the TextPos.Line of the first physical row. Reserve
// line zero for an item's leading blank, whether drawn by the item or
// inserted by spaced. If no blank is drawn its text still starts at one,
// so a new neighbor cannot renumber it. The banner has no separator.
func firstPosition(key string, lines []string) int {
	if key == state.BannerKey || len(lines) == 0 || lines[0] == "" {
		return 0
	}

	return 1
}

// withBlank are lines after a blank line when blank says so.
func withBlank(lines []string, blank bool) []string {
	if !blank {
		return lines
	}

	return append([]string{""}, lines...)
}

// spacedLines are an item's own lines and whether the transcript draws a
// blank line above them, so a walk can count an item's lines without
// copying them.
func (c *Cache) spacedLines(s *state.State, i, w int) (lines []string, blank bool) {
	lines = c.ownLines(s, i, w)

	h := c.measure(s, i, w, lines)
	h.gap = c.spaced(s, i, w, h)
	if h.gap && c.canMeasure(s, &s.Items[i], w) {
		c.recordHeight(s, i, h)
	}

	return lines, h.gap
}

// spaced checks the nearest visible neighbor and never doubles an existing
// blank line. The first item drawn gets none.
func (c *Cache) spaced(s *state.State, i, w int, h itemHeight) bool {
	if h.rows == 0 || h.firstBlank {
		return false
	}
	for j := i - 1; j >= 0; j-- {
		j = groupStart(s, j)
		above, ok := c.measured(s, j, w)
		if !ok {
			above = c.measure(s, j, w, c.ownLines(s, j, w))
		}
		if above.rows == 0 {
			continue
		}

		separate := h.apart || above.apart || (!s.Details && updateAndTool(s.Items[j].Kind, s.Items[i].Kind))

		return !above.lastBlank && separate
	}

	return false
}

// Compact updates stand apart from tool activity on either side, while
// consecutive one-line calls stay together.
func updateAndTool(a, b state.Kind) bool {
	return (a == state.KindAssistant && b == state.KindTool) ||
		(a == state.KindTool && b == state.KindAssistant)
}

// apart is an item with a blank line above and below it: your message on
// its band, a new setting's note, and a tool call of more than one line (a
// file edit with its diff, or a call with a second line), while one-line
// calls stay together.
func apart(it *state.Item, lines []string) bool {
	return it.Kind == state.KindUser || (it.Kind == state.KindNotice && it.Level == session.LevelNewSetting) ||
		(it.Kind == state.KindTool && (len(it.Diff) > 0 || len(lines) > 1))
}

// ownLines are an item's lines, with the message selected to go back to
// (state.Backtrack) marked, as Codex highlights it.
func (c *Cache) ownLines(s *state.State, i, w int) []string {
	it := &s.Items[i]
	if s.Backtrack != nil && it.Key == s.Backtrack.Key {
		marked := c.styles.bandLines("▶ ", it.Text, c.styles.selected.Render("  ↵ edit from here"), w)

		return append(marked, c.styles.imageLines(it.Raw, w)...)
	}

	f := s.RunFold(it)
	if f != nil && !f.Expanded {
		if f.First != it.Key {
			return nil
		}

		return []string{c.styles.foldLine(f, w)}
	}
	var lines []string
	if g := s.ToolGroup(it); g == nil || g.Expanded || g.First == it.Key {
		lines = c.lines(it, w, s.Now, view{reasoning: s.ShowReasoning, details: s.Details, group: g, active: s.ActiveCommand(g)})
	}
	if f != nil && f.First == it.Key {
		// The open fold's header comes first; the cached lines stay as
		// they are.
		return append([]string{c.styles.foldLine(f, w)}, lines...)
	}

	return lines
}

// focusKey is the item the window holds still on: the search's match, or
// else the message selected to go back to; "" for none.
func focusKey(s state.State) string {
	if key := s.Find.Key(); key != "" {
		return key
	}
	if s.Backtrack != nil {
		return s.Backtrack.Key
	}

	return ""
}

// fade dims the window's lines outside the selected message while going
// back, so the message stands out. The selected message is lines [from,
// from+n) of the window. Fading the copies leaves cached items intact.
func (st *Styles) fade(window []string, from, n int) {
	for j, l := range window {
		if l != "" && (j < from || j >= from+n) && !isImageRow(l) {
			window[j] = st.faded(l)
		}
	}
}

// faded is a line in the dim color: its colors and weights give way to the
// theme's dim, and only backgrounds, such as the band, stay.
func (st *Styles) faded(line string) string {
	return st.dimOn + sgr.ReplaceAllStringFunc(line, st.fadeSGR) + "\x1b[m"
}

// fadeSGR keeps an SGR's resets and backgrounds and drops the rest; after
// a reset the dim foreground comes back.
func (st *Styles) fadeSGR(seq string) string {
	params := strings.Split(seq[2:len(seq)-1], ";")
	var kept []string
	reset := false
	for i := 0; i < len(params); i++ {
		switch p := params[i]; p {
		case "", "0":
			kept, reset = append(kept, "0"), true
		case "38", "48", "58":
			n := extendedColorLen(params[i+1:])
			if p == "48" {
				kept = append(kept, params[i:i+1+n]...)
			}
			i += n
		default:
			if isBackground(p) {
				kept = append(kept, p)
			}
		}
	}
	if reset {
		kept = append(kept, st.dimOn[2:len(st.dimOn)-1])
	}
	if len(kept) == 0 {
		return ""
	}

	return "\x1b[" + strings.Join(kept, ";") + "m"
}

// extendedColorLen is how many parameters follow 38, 48, or 58: 5;n or
// 2;r;g;b.
func extendedColorLen(rest []string) int {
	switch {
	case len(rest) > 0 && rest[0] == "5":
		return min(2, len(rest))
	case len(rest) > 0 && rest[0] == "2":
		return min(4, len(rest))
	}

	return 0
}

// isBackground reports whether an SGR parameter sets or clears the
// background: 40–47, 49, or 100–107.
func isBackground(p string) bool {
	return (len(p) == 2 && p[0] == '4' && p[1] != '8') || (len(p) == 3 && p[:2] == "10" && p[2] <= '7')
}
