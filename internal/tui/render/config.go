package render

import (
	"fmt"

	"github.com/charmbracelet/x/ansi"

	"github.com/viktordanov/uah/internal/tui/state"
)

// configLines draw the /config panel above the composer, after Claude
// Code's settings list: a row per setting with its value and where the
// value comes from, the selected row in the accent band, and the keys. A
// setting new since the last run has a ✦ and "new" in the accent. The
// panel keeps its height: the rows show while their values load, and the
// help takes as many rows as the longest one.
func (st *Styles) configLines(s state.State, w int) []string {
	p := s.Config
	title := st.accent.Render(" Settings")
	switch {
	case p.Values == nil:
		title += st.dim.Render(" · loading…")
	case p.Path != "":
		title += st.dim.Render(" · saved to " + home(s.Home, p.Path))
	}
	out := []string{ansi.Truncate(title, w, "…")}
	rows := s.ConfigRows()
	for i, row := range rows {
		value := row.Value
		switch {
		case i == p.Index && p.Editing:
			value = p.Input + "▏"
		case row.Toggle() && value == "on":
			value = st.ok.Render(value)
		}
		label := fmt.Sprintf("%-26s", row.Label)
		source := st.dim.Render(row.Source)
		mark, name := "   ", label
		if row.New {
			source += " " + st.accent.Render("new")
			mark, name = st.accent.Render(" ✦ "), st.accent.Render(label)
		}
		line := mark + name + " " + padTo(value, 30) + " " + source
		if i == p.Index {
			line = st.selected.Render(" › "+label) + " " + st.bold.Render(padTo(value, 30)) + " " + source
		}
		out = append(out, ansi.Truncate(line, w, "…"))
	}
	out = append(out, st.configHelp(rows, p.Index, w)...)
	hint := "   ↑↓ choose · enter or space change · ←→ cycle · esc close"
	if p.Editing {
		hint = "   type a value · enter save · esc cancel"
	}

	return append(out, st.dim.Render(ansi.Truncate(hint, w, "…")))
}

// configHelp is the selected row's help, wrapped, and padded to the height
// of the longest help, so moving between rows never moves the panel.
func (st *Styles) configHelp(rows []state.ConfigRow, index, w int) []string {
	height := 0
	for _, r := range rows {
		if r.Help != "" {
			height = max(height, len(wrapPrefixed(r.Help, w, "   ", "   ")))
		}
	}
	var lines []string
	if index < len(rows) && rows[index].Help != "" {
		lines = styleLines(wrapPrefixed(rows[index].Help, w, "   ", "   "), st.dim)
	}
	for len(lines) < height {
		lines = append(lines, "")
	}

	return lines
}

// padTo pads styled text to n columns.
func padTo(text string, n int) string {
	if gap := n - ansi.StringWidth(text); gap > 0 {
		return text + fmt.Sprintf("%*s", gap, "")
	}

	return text
}
