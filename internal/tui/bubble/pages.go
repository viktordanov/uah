package bubble

import (
	"context"

	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/internal/tui/state"
	"github.com/viktordanov/uah/internal/tui/term"
)

// HistoryPageSize is a run count. Even very short runs usually fill
// several screens per page. Search asks for all remaining runs at once.
const HistoryPageSize = 32

type historyPages struct {
	older   *session.HistoryCursor
	active  *pageRequest
	retry   bool // an explicit user action can retry a failed page
	pending int  // rows requested before the loaded beginning
}

func (p *historyPages) reset(older *session.HistoryCursor) {
	if p.active != nil {
		p.active.cancel()
	}
	*p = historyPages{older: older}
}

type pageRequest struct {
	cancel context.CancelFunc
	search bool
}

type olderMsg struct {
	gen     int
	request *pageRequest
	page    session.HistoryPage
	err     error
}

// requestHistory runs off the update loop, at most once per cursor. A
// search must see the whole transcript; rewind only needs another page
// when the requested message predates the ones already offered.
func (m *Model) requestHistory() term.Cmd {
	if m.pages.older == nil {
		return nil
	}
	if m.st.OlderRuns == 0 || m.st.Quitting {
		m.pages.reset(nil)

		return nil
	}
	search := m.st.Find != nil && m.st.Find.Searching
	if req := m.pages.active; req != nil && req.search && !search {
		req.cancel() // cancelled search, don't keep reading the entire session
		m.pages.active = nil
	}
	if m.pages.active != nil || m.st.Mode != state.ModeChat || m.st.ViewShown() {
		return nil
	}
	count := HistoryPageSize
	switch {
	case search:
		count = 0
	case m.st.Backtrack != nil && m.st.Backtrack.Earlier > 0:
	case m.st.Backtrack != nil || m.st.Find != nil:
		return nil
	case m.pages.pending > 0:
	case m.pages.retry || m.st.Scroll == 0 || m.cache.MaxScroll() < 0:
		return nil
	}
	ctx, cancel := context.WithCancel(m.ctx)
	req := &pageRequest{cancel: cancel, search: search}
	m.pages.active = req
	gen, from := m.gen, m.pages.older

	return func() term.Msg {
		defer cancel()
		page, err := from.Previous(ctx, count)

		return olderMsg{gen: gen, request: req, page: page, err: err}
	}
}

func (m Model) onOlder(msg olderMsg) (term.Model, term.Cmd) {
	if m.gen != msg.gen || m.pages.active != msg.request || m.st.OlderRuns == 0 {
		return m, nil // switched session, /clear or an already applied result
	}
	if msg.err != nil {
		m.pages.reset(m.pages.older)
		m.pages.retry = true

		return m.dispatch(state.HistoryPrepended{Err: msg.err})
	}
	pending := m.pages.pending
	m.pages.reset(msg.page.Older)
	next, cmd := m.dispatch(state.HistoryPrepended{Runs: msg.page.Runs, Remaining: msg.page.Older.Len()})
	if pending > 0 && m.st.Backtrack == nil && m.st.Find == nil && !m.st.ViewShown() {
		if nm, ok := next.(Model); ok {
			moved, step := nm.scrollAfterPage(pending)

			return moved, term.Batch(cmd, step)
		}
	}

	return next, cmd
}

// A held drag may have stopped its edge timer at the previous page's
// boundary. Resume it with the same pointer and the newly visible rows.
func (m Model) scrollAfterPage(lines int) (term.Model, term.Cmd) {
	moved, step := m.dispatch(state.ScrollBy{Lines: lines})
	nm, ok := moved.(Model)
	if !ok || nm.st.Selection == nil || !nm.st.Selection.Dragging {
		return moved, step
	}
	nm.View()
	next, drag := nm.drag(nm.pointer.x, nm.pointer.y)

	return next, term.Batch(step, drag)
}
