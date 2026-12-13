package render

import (
	"github.com/charmbracelet/x/ansi"

	"github.com/viktordanov/uah/internal/tui/state"
)

// A user band starts with the separator and one row of padding. Pin
// only after the actual first line has left the viewport.
const firstPromptLine = 2

// One row per window, invalidated on a cut, resize or mode change.
type promptPin struct {
	key     string
	version int
	line    string
}

func (v *viewport) pinPrompt(first rowPoint, out []string) bool {
	s := v.s
	if s.NoPromptPin || s.Details || s.Backtrack != nil || s.Find != nil || v.h < 3 || v.w < 4 || first.item < 0 {
		return false
	}
	it := s.PromptAt(first.item)
	if it == nil || it.Input == state.InputFailed || (it == &s.Items[first.item] && first.line <= firstPromptLine) {
		return false
	}

	pin := &v.c.pin
	if pin.key != it.Key || pin.version != it.Version {
		*pin = promptPin{key: it.Key, version: it.Version}
		if text := it.PromptLine(); text != "" {
			st := v.c.styles
			pin.line = st.band(st.accent.Render("λ ")+ansi.Truncate(untab(text), v.w-2, "…"), v.w)
		}
	}
	if pin.line == "" {
		return false
	}
	out[0] = pin.line

	return true
}
