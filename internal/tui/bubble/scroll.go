package bubble

import "github.com/viktordanov/uah/internal/tui/state"

func (m Model) approvalCoversTranscript() bool {
	return len(m.st.Approvals) != 0 && m.cache.ApprovalCoversTranscript(m.st, m.frame())
}

// anchor reports the window to the state after each update while it is
// pinned (state/scroll.go): the renderer draws it from the anchor, so new
// output below it or a change above it does not move it, and the state
// learns the lines below it and whether output arrived. It lays out the
// frame the terminal draws next, whose items the cache then holds.
func (m Model) anchor() Model {
	st := m.st
	if m.st.ViewShown() { // else the session's transcript shows: render/screen.go
		st = *m.st.View.St
	}
	if m.approvalCoversTranscript() {
		// An older page can arrive while a resize hides a selection.
		// Cancel its edge steps before Prepend can apply them. Keep
		// the anchor and any explicit movement from the user.
		if m.st.Selection != nil && m.st.Selection.Dragging {
			m.st, _ = state.Reduce(m.st, state.ClearSelection{})
		}
		m.pointer.dragged = false

		return m
	}
	if !m.st.CanScrollTranscript() {
		m.pointer.dragged = false // an outstanding tick cannot resume a hidden drag on exit

		return m
	}
	if !st.Pinned() || m.w <= 0 || m.h <= 0 {
		return m
	}
	m.View()
	// Reported even when unchanged, since the report also records the
	// layout it was drawn in (a resize may change no line below).
	report := m.cache.AnchorReport(m.w, m.h)
	// Use this frame's edge: a held pointer can move back inside, or
	// the transcript can grow above it, before the next page arrives.
	report.LeftTopEdge = m.pointer.dragged && m.cache.Edge(m.pointer.y) >= 0
	m.st, _ = state.Reduce(m.st, report)

	return m
}
