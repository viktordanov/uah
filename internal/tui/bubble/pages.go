package bubble

import (
	"context"
	"time"

	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/internal/tui/state"
	"github.com/viktordanov/uah/internal/tui/term"
)

// HistoryPageSize is a run count. Even very short runs usually fill
// several screens per page. Search yields between pages too.
const HistoryPageSize = 32

type historyPages struct {
	older  *session.HistoryCursor
	active *pageRequest
	step   *scrollStepMsg
	retry  bool // an explicit user action can retry a failed page
}

func (p *historyPages) reset(older *session.HistoryCursor) {
	if p.active != nil {
		p.active.cancel()
	}
	*p = historyPages{older: older}
}

type pageRequest struct {
	cancel  context.CancelFunc
	search  bool
	restore *state.HistorySource
}

type scrollStepMsg struct{ gen int }

type olderMsg struct {
	gen      int
	request  *pageRequest
	page     session.HistoryPage
	prepared state.HistoryPrepended
	err      error
}

// Only one history read can be in flight. Restoring a visited page does
// not move the cursor for unseen messages.
func (m *Model) requestHistory() term.Cmd {
	restore := m.st.HistoryNeeded()
	if m.st.PendingScroll == 0 {
		m.pages.step = nil // a queued step lost its rows to an overlay or cancellation
	}
	if m.st.Quitting || (m.st.OlderRuns == 0 && m.st.PendingScroll == 0 && restore == nil) {
		m.pages.reset(nil)

		return nil
	}
	search := m.st.Find != nil && m.st.Find.Searching
	m.pages.cancelStale(search, restore)
	if m.pages.active != nil || m.pages.step != nil || m.st.Mode != state.ModeChat || m.st.ViewShown() {
		return nil
	}
	if restore != nil && !search {
		if m.pages.retry && !m.historyRequested() {
			return nil
		}

		return m.readPage(&pageRequest{restore: restore}, restore)
	}

	return m.nextHistoryStep(search)
}

func (p *historyPages) cancelStale(search bool, restore *state.HistorySource) {
	if req := p.active; req != nil && ((req.search && !search) || (req.restore != nil && req.restore != restore)) {
		req.cancel()
		p.active = nil
	}
}

func (m *Model) historyRequested() bool {
	return m.st.PendingScroll != 0 || m.st.Find != nil || m.st.Backtrack != nil
}

func (m *Model) nextHistoryStep(search bool) term.Cmd {
	switch {
	case search:
	case m.st.Backtrack != nil && m.st.Backtrack.Earlier > 0:
	case !m.st.CanScrollTranscript() || m.approvalCoversTranscript():
		return nil
	case m.st.PendingScroll != 0:
		// A burst of input can span several frames in one page. Finish
		// walking the loaded rows before requesting another disk read.
		if m.st.PendingScroll < 0 || m.st.OlderRuns == 0 || m.cache.MaxScroll() < 0 {
			if m.w <= 0 || m.h <= 0 {
				return nil
			}
			step := &scrollStepMsg{gen: m.gen}
			m.pages.step = step

			return func() term.Msg { return step }
		}
	case m.st.RefillAfterRewind: // already at the bottom, but no visible rows remain
	case m.pages.retry || m.st.Scroll == 0 || m.cache.MaxScroll() < 0:
		return nil
	}
	if m.pages.older == nil {
		return nil
	}

	return m.readPage(&pageRequest{search: search}, &state.HistorySource{Before: m.pages.older, Count: HistoryPageSize})
}

func (m *Model) readPage(req *pageRequest, source *state.HistorySource) term.Cmd {
	ctx, cancel := context.WithCancel(m.ctx)
	req.cancel = cancel
	m.pages.active = req
	gen, reader := m.gen, m.historyReader()
	var query string
	if req.search {
		query = m.st.Find.Query
	}

	return func() term.Msg {
		defer cancel()
		msg := reader.read(ctx, source, query)
		msg.gen, msg.request = gen, req

		return msg
	}
}

// Keep only immutable inputs in a read, never the displayed transcript.
type pageReader struct {
	now      time.Time
	home, id string
}

func (m *Model) historyReader() pageReader {
	return pageReader{m.st.Now, m.st.Home, m.st.SessionID}
}

func (r pageReader) read(ctx context.Context, source *state.HistorySource, query string) olderMsg {
	page, err := source.Before.Previous(ctx, source.Count)
	msg := olderMsg{page: page, err: err}
	if err == nil {
		msg.prepared, msg.err = state.PrepareHistory(ctx, r.now, r.home, state.HistoryLoaded{SessionID: r.id, Runs: page.Runs, OlderRuns: page.Older.Len()})
		msg.page.Runs = nil
		if msg.err == nil {
			msg.err = msg.prepared.From(ctx, source, query)
		}
	}

	return msg
}

func (m Model) onHistory(msg term.Msg) (term.Model, term.Cmd) {
	switch msg := msg.(type) {
	case *scrollStepMsg:
		if m.pages.step == msg && m.gen == msg.gen {
			m.pages.step = nil

			return m.moveHistory(state.ContinueScroll{})
		}
	case olderMsg:
		if m.gen != msg.gen || msg.request == nil || m.pages.active != msg.request {
			return m, nil // switched session, /clear or an already applied result
		}
		if restore := msg.request.restore; restore != nil {
			m.pages.reset(m.pages.older)
			if restore != m.st.HistoryNeeded() {
				return m, nil
			}
			if msg.err != nil {
				m.pages.retry = true
				msg.prepared = restore.Failure(msg.err)
			}

			return m.moveHistory(msg.prepared)
		}
		if m.st.OlderRuns == 0 {
			return m, nil
		}
		if msg.err != nil {
			m.pages.reset(m.pages.older)
			m.pages.retry = true

			return m.now().dispatch(state.HistoryPrepended{Err: msg.err})
		}
		m.pages.reset(msg.page.Older)

		e := msg.prepared
		e.Runs, e.Remaining, e.OlderStats = msg.page.Runs, msg.page.Older.Len(), msg.page.OlderStats

		return m.moveHistory(e)
	}

	return m, nil
}

func (m Model) moveHistory(intent any) (term.Model, term.Cmd) {
	drag := m.pointer.dragged && m.st.PendingScroll > 0 && m.scrollingSelection()
	next, cmd := m.dispatch(intent)
	if nm, ok := next.(Model); ok && drag {
		// A held drag may have stopped its edge timer at the previous
		// page. Resume it with the same pointer and the new rows.
		nm.View()
		moved, step := nm.drag(nm.pointer.x, nm.pointer.y)

		return moved, term.Batch(cmd, step)
	}

	return next, cmd
}
