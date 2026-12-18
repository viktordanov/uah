package bubble

import (
	"time"

	"github.com/viktordanov/uah/internal/tui/render"
	"github.com/viktordanov/uah/internal/tui/state"
	"github.com/viktordanov/uah/internal/tui/term"
)

// onPointer sends the mouse to the peek overlay while it is open, else the
// wheel to scrolling and the buttons, and the edge scroll's tick, to
// onMouse.
func (m Model) onPointer(msg term.Msg) (term.Model, term.Cmd) {
	if _, ok := msg.(edgeMsg); ok {
		return m.onMouse(msg) // the edge scroll's tick stops by itself
	}
	if _, ok := msg.(term.MouseClickMsg); ok {
		// Any press, on the pill or the composer too, cancels a clicked
		// link; one on the transcript counts as a double click there.
		m = m.cancelLink()
	}
	if m.st.Peek != nil {
		m.pointer.group, m.pointer.run = "", false
		return m.onPeekMouse(msg)
	}
	if group, clicked := m.groupClick(msg); clicked {
		return m.dispatch(group)
	}
	if wheel, ok := msg.(term.MouseWheelMsg); ok {
		return m.onWheel(wheel)
	}

	return m.onMouse(msg)
}

// A press still starts ordinary text selection. Toggle only on release
// over the same header, with no drag or intervening scroll.
func (m *Model) groupClick(msg term.Msg) (state.ToggleToolGroup, bool) {
	key, run := m.pointer.group, m.pointer.run
	m.pointer.group, m.pointer.run = "", false
	switch e := msg.(type) {
	case term.MouseClickMsg:
		if e.Button == term.MouseLeft {
			if group, ok := m.cache.ToolGroupAt(&m.st, e.X, e.Y); ok {
				m.pointer.group, m.pointer.run = group.Key, group.Run
			}
		}
	case term.MouseReleaseMsg:
		if key != "" && e.Button == term.MouseLeft && (m.st.Selection != nil || m.st.ViewShown()) {
			group, ok := m.cache.ToolGroupAt(&m.st, e.X, e.Y)
			return group, ok && key == group.Key && run == group.Run // a run's header heads its first group too
		}
	}

	return state.ToggleToolGroup{}, false
}

// cancelLink drops a clicked link still waiting out the double click's
// window: a press, a key, or a paste means the user moved on.
func (m Model) cancelLink() Model {
	if m.st.LinkWaiting() {
		m.st, _ = state.Reduce(m.st, state.CancelLink{})
	}

	return m
}

// onMouse turns the reported mouse into selection intents: the left
// button's press, drag, and release on the transcript (state/selection.go).
// A press elsewhere clears the selection; the composer keeps its own
// editing. The picker and the agent view take no selection. A drag held at
// the transcript's edge scrolls it on edgeMsg's tick.
func (m Model) onMouse(msg term.Msg) (term.Model, term.Cmd) {
	if _, ok := msg.(edgeMsg); ok {
		return m.edgeScroll()
	}
	if click, ok := msg.(term.MouseClickMsg); ok && click.Button == term.MouseLeft && m.st.CanScrollTranscript() && m.cache.OnPill(click.X, click.Y) {
		return m.dispatch(state.ScrollToBottom{}) // also in the agent view
	}
	if !m.st.CanSelectTranscript() {
		return m, nil
	}
	switch msg := msg.(type) {
	case term.MouseClickMsg:
		if msg.Button != term.MouseLeft {
			return m, nil
		}
		at, text, ok := m.cache.At(msg.X, msg.Y, false)
		if !ok {
			if m.st.Selection == nil {
				return m, nil
			}

			return m.dispatch(state.ClearSelection{})
		}
		// A delayed page or a previous drag's edge tick must not turn
		// a fresh click into a selection.
		m.pointer.x, m.pointer.y, m.pointer.dragged = msg.X, msg.Y, false
		press := state.MousePress{At: at, Text: text, When: m.deps.Now()}
		if l, ok := m.cache.LinkAt(msg.X, msg.Y); ok {
			press.Link = &l // a click opens it (state/links.go)
		}

		return m.dispatch(press)
	case term.MouseMotionMsg:
		return m.drag(msg.X, msg.Y)
	case term.MouseReleaseMsg:
		if m.st.Selection == nil {
			return m, nil
		}

		return m.dispatch(state.MouseRelease{})
	}

	return m, nil
}

// scrollingSelection lets wheel, page delivery and edge ticks extend
// only a drag on the transcript that owns manual scrolling.
func (m Model) scrollingSelection() bool {
	sel := m.st.Selection

	return sel != nil && sel.Dragging && m.st.CanSelectTranscript() && m.st.CanScrollTranscript()
}

// drag moves a selection's head to the mouse. Held on the transcript's
// top row, or below its last, it selects to the edge and starts the edge
// scroll, which goes on while the mouse stays there.
func (m Model) drag(x, y int) (term.Model, term.Cmd) {
	if sel := m.st.Selection; sel == nil || !sel.Dragging {
		return m, nil
	}
	m.pointer.x, m.pointer.y, m.pointer.dragged = x, y, true
	var cmds []term.Cmd
	// Selection and copy still work on the focused rows of a search
	// or rewind, without starting a timer for the window behind it.
	if m.cache.Edge(y) != 0 && !m.edgeTicking && m.st.CanScrollTranscript() {
		m.edgeTicking = true
		cmds = append(cmds, edgeTick())
	}
	at, _, ok := m.cache.At(x, y, true)
	if !ok {
		return m, term.Batch(cmds...)
	}
	model, cmd := m.dispatch(state.MouseDrag{At: at})

	return model, term.Batch(append(cmds, cmd)...)
}

const (
	// edgeInterval is the edge scroll's tick: a line a tick on the edge
	// row, a line more for each row past it, up to edgeMaxLines.
	edgeInterval = 50 * time.Millisecond
	edgeMaxLines = 8
)

// edgeMsg is the edge scroll's tick.
type edgeMsg struct{}

func edgeTick() term.Cmd {
	return term.Tick(edgeInterval, func(time.Time) term.Msg { return edgeMsg{} })
}

// edgeScroll scrolls a drag held at the transcript's edge and moves the
// selection's head with the text under the mouse. The tick stops when the
// drag ends, the mouse leaves the edge, or the transcript cannot scroll
// further that way, so nothing runs while the mouse rests; a move starts
// it again.
func (m Model) edgeScroll() (term.Model, term.Cmd) {
	m.edgeTicking = false
	edge := m.cache.Edge(m.pointer.y)
	if !m.pointer.dragged || edge == 0 || !m.scrollingSelection() {
		return m, nil
	}
	lines := -max(min(edge, edgeMaxLines), -edgeMaxLines) // up is positive
	// Crossing between measured and estimated tail heights can leave
	// the distance unchanged even when we moved. Compare the rendered
	// bottom rows, including the line within a multiline item.
	before, _ := m.cache.Anchor()
	model, cmd := m.scrollStep(state.ScrollBy{Lines: lines, Edge: true})
	m = model.(Model) //nolint:forcetypeassert // scrollStep returns a Model
	m.View()          // Update reports this frame's movement past the loaded edge
	if after, _ := m.cache.Anchor(); after == before {
		return m, cmd // at the top or the bottom
	}
	m.edgeTicking = true
	cmds := []term.Cmd{cmd, edgeTick()}
	if at, _, ok := m.cache.At(m.pointer.x, m.pointer.y, true); ok {
		model, drag := m.dispatch(state.MouseDrag{At: at})
		m = model.(Model) //nolint:forcetypeassert // dispatch returns a Model
		cmds = append(cmds, drag)
	}

	return m, term.Batch(cmds...)
}

// copySelection writes the selected text to the clipboard twice: as OSC 52,
// which the terminal handles (also over ssh), and with the system's own
// tool (Deps.CopyText), for terminals that ignore OSC 52. Then a toast
// says how many lines.
func (m Model) copySelection() term.Cmd {
	text, lines := render.SelectedText(m.st, m.cache, m.frame())
	if text == "" {
		return nil
	}
	ctx, write, now := m.ctx, m.deps.CopyText, m.deps.Now

	return term.Batch(term.SetClipboard(text), func() term.Msg {
		if write != nil {
			_ = write(ctx, text) // no tool: OSC 52 alone
		}

		return state.Copied{Lines: lines, At: now()}
	})
}
