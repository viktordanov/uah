package render

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"github.com/viktordanov/uah/internal/tui/state"
)

// SideRows wraps only when an exchange, width or theme changes. The rows
// live in the panel, never in the main transcript's markdown or layout cache.
func (st *Styles) SideRows(chat state.SideChat, pending string, width int) []string {
	var rows []string
	if chat.Omitted {
		rows = append(rows, st.dim.Render("Older side replies forgotten."))
	}
	question := func(text string) {
		if len(rows) > 0 {
			rows = append(rows, "")
		}
		rows = append(rows, wrapPrefixed(text, width, st.accent.Render("› "), "  ")...)
	}
	for _, msg := range chat.Pairs {
		if msg.Assistant {
			rows = append(rows, wrapPrefixed(msg.Text, width, "  ", "  ")...)
		} else {
			question(msg.Text)
		}
	}
	if pending != "" {
		question(pending)
		rows = append(rows, st.dim.Render("  Thinking…"))
	}
	if len(rows) == 0 {
		rows = styleLines(wrapPrefixed("Your model sees up to six recent messages and your side questions. Follow-ups stay here until you close this panel. No tools or saved session.", width, "", ""), st.dim)
	}

	return rows
}

// SideFrame shares terminal geometry with the file preview. Top counts
// wrapped rows in the bounded side chat.
type SideFrame struct {
	Width, Height, Top int
	Rows               []string
	Composer           string
	ComposerHeight     int
	Warning            string
}

func (f SideFrame) Visible() int {
	return max(1, PeekRows(f.Width, f.Height)-1-f.ComposerHeight)
}

// SidePanel returns the screen and composer origin in terminal cells.
func (st *Styles) SidePanel(base string, s state.State, f SideFrame) (string, int, int) {
	if f.Width <= 0 || f.Height <= 0 {
		return "", -1, -1
	}
	x, y, w, h := PeekRect(f.Width, f.Height)
	if w < panelMin || h < 5 {
		return ansi.Truncate("btw · esc close · resize to type", w, ""), -1, -1
	}
	top := clampTop(f.Top, len(f.Rows), f.Visible())
	end := min(len(f.Rows), top+f.Visible())
	body := make([]string, f.Visible(), h-2)
	copy(body, f.Rows[top:end])
	status := "Main idle"
	if s.Working() {
		status = "Main working"
	}
	note := st.dim.Render(status + " · " + state.Printable(s.Settings.Model) + " · text only")
	_, approval := s.PendingApproval()
	_, question := s.PendingQuestions()
	switch {
	case approval || question:
		note = st.warn.Render("Main needs you · esc closes this chat")
	case f.Warning != "":
		note = st.warn.Render(f.Warning)
	}
	body = append(body, note)
	cy := y + 1 + len(body)
	body = append(body, strings.Split(f.Composer, "\n")...)
	hint := "esc close & forget · enter ask"
	if len(f.Rows) > f.Visible() {
		hint = fmt.Sprintf("esc close · pgup/pgdn %d–%d of %d", top+1, end, len(f.Rows))
	}
	panel := st.panel("By the way · memory only", st.accent, body, hint, w)
	lines := overlayAt(strings.Split(base, "\n"), panel, x, y, w, f.Height)

	return strings.Join(lines, "\n"), x + 2, cy
}
