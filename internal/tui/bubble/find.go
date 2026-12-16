package bubble

import (
	"context"
	"time"

	"github.com/viktordanov/uah/internal/tui/state"
	"github.com/viktordanov/uah/internal/tui/term"
)

// findPause lets a quick typist's keys settle before a search starts: a
// key within it makes the search stale before it reads anything.
const findPause = 40 * time.Millisecond

// onFindKey maps a key while the transcript search is open: text edits
// the query until enter, then j and k move; ↑ and ↓ move either way.
// Enter on a match after that leaves with the window where it is.
func (m Model) onFindKey(msg term.KeyPressMsg) (term.Model, term.Cmd) {
	browsing := m.st.Find.Browsing
	switch key := msg.String(); {
	case key == keyUp || (browsing && key == "k"):
		return m.dispatch(state.FindMove{Delta: -1})
	case key == keyDown || (browsing && key == "j"):
		return m.dispatch(state.FindMove{Delta: 1})
	case key == keyEnter && browsing && m.st.Find.Key() != "":
		if m.st.Order(m.st.Find.Key()) < 0 {
			return m, nil // wait for the requested match to be visible
		}
		m.View() // the frame the window shows now, laid out in the cache
		at, scroll := m.cache.Anchor()

		return m.dispatch(state.FindStay{At: at, Scroll: scroll, Width: m.w})
	case key == keyEnter:
		return m.dispatch(state.FindEnter{})
	case key == keyEsc:
		return m.dispatch(state.FindEsc{})
	case key == keyCtrlC:
		return m.dispatch(state.FindCancel{})
	case !browsing && (key == keyBackspace || key == "ctrl+h"):
		return m.dispatch(state.FindType{Text: "\b"})
	}
	if !browsing && msg.Text != "" && msg.Mod&(term.ModCtrl|term.ModAlt) == 0 {
		return m.dispatch(state.FindType{Text: msg.Text})
	}

	return m, nil
}

// The update loop replaces a worker's context when the user types again
// or closes search. A large replay can then stop inside a page read.
type searchWork struct {
	cancel context.CancelFunc
}

func (s *searchWork) stop() {
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}
}

// findInTranscript searches off the update loop, after a short pause.
func (m Model) findInTranscript(e state.EffFindInTranscript) term.Cmd {
	m.search.stop()
	ctx, cancel := context.WithCancel(m.ctx)
	m.search.cancel = cancel
	stale := func() bool { return ctx.Err() != nil }
	reader := m.historyReader()

	return func() term.Msg {
		defer cancel()
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(findPause):
		}
		var keys []string
		begin := 0
		for i, d := range e.Docs {
			if d.Page == nil {
				continue
			}
			keys = append(keys, state.FindIn(e.Docs[begin:i], e.Query, stale)...)
			if stale() {
				return nil
			}
			msg := reader.read(ctx, d.Page, e.Query)
			if stale() {
				return nil
			}
			if msg.err != nil {
				return state.Found{Gen: e.Gen, Err: msg.err}
			}
			keys = append(keys, msg.prepared.Matches()...)
			begin = i + 1
		}
		keys = append(keys, state.FindIn(e.Docs[begin:], e.Query, stale)...)
		if stale() {
			return nil
		}

		return state.Found{Gen: e.Gen, Keys: keys}
	}
}
