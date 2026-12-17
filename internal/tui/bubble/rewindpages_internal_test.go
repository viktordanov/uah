package bubble

import (
	"errors"
	"fmt"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/internal/tui/state"
	"github.com/viktordanov/uah/internal/tui/term"
)

func rewindWindow(t *testing.T, page session.HistoryPage) Model {
	t.Helper()
	m := New(t.Context(), Deps{})
	m.st, _ = state.Reduce(m.st, state.HistoryLoaded{SessionID: "page", Runs: page.Runs, OlderRuns: page.Older.Len()})
	m.pages.reset(page.Older)
	m.ticking = true
	pageUpdate(&m, term.WindowSizeMsg{Width: 100, Height: 25})
	require.Nil(t, m.pages.active, "resume alone stays lazy")

	return m
}

// Exercise the live event path. An idle session has no other work except
// waiting for its next event, which the closed channel completes at once.
func applyRewind(t *testing.T, m *Model, id string) term.Cmd {
	t.Helper()
	batches := make(chan []core.Event)
	close(batches)
	msg := eventsMsg{gen: m.gen, batches: batches, events: []core.Event{engine.Rewound{MessageID: id, Tokens: 17}}}
	next, cmd := m.Update(msg)
	*m = next.(Model)
	if batch, ok := cmd().(term.BatchMsg); ok {
		require.Len(t, batch, 2)
		require.IsType(t, sessionClosedMsg{}, batch[0]())

		return batch[1]
	}

	return nil
}

func TestPageRewindAtLoadedBoundary(t *testing.T) {
	const latest = HistoryPageSize + 1
	m := rewindWindow(t, singleMessagePages(t, "page", latest+1))
	m.composer.SetValue("/rewind")
	pageUpdate(&m, term.KeyPressMsg{Code: term.KeyEnter})
	require.NotNil(t, m.st.Backtrack)
	require.Equal(t, fmt.Sprintf("msg:m%d", latest), m.st.Backtrack.Key)
	pageUpdate(&m, term.KeyPressMsg{Code: term.KeyEnter})
	require.Equal(t, fmt.Sprintf("needle %d", latest), m.Draft())
	require.Nil(t, m.pages.active, "selection alone is not a cut")
	read := applyRewind(t, &m, fmt.Sprintf("m%d", latest))
	m.View()
	at, _ := m.cache.Anchor()
	require.Empty(t, at.Key, "the only rows left by this cut are hidden")
	require.NotNil(t, read, "without a request the transcript stays blank")
	pageUpdate(&m, read())
	assert.Contains(t, ansi.Strip(m.View().Content), fmt.Sprintf("λ needle %d", latest-1))
	assert.Equal(t, fmt.Sprintf("needle %d", latest), m.Draft())
	assert.Equal(t, int64(17), m.st.ContextUsed)
	assert.Equal(t, 1, m.st.OlderRuns)
	assert.Nil(t, m.pages.active, "one visible page was enough")
	assert.False(t, m.st.Pinned())
	assert.Nil(t, m.st.Selection)
}

func hiddenRewindRun() session.LoadedRun {
	run := pagedRun("hidden", 1)
	run.Events = append(run.Events, engine.Rewound{MessageID: "hidden-00"})

	return run
}

func TestPageRewindSkippedOrCanceled(t *testing.T) {
	page := singleMessagePages(t, "page", HistoryPageSize+2)
	t.Run("hidden on initial resume", func(t *testing.T) {
		h := page
		h.Runs = []session.LoadedRun{hiddenRewindRun()}
		m := rewindWindow(t, h)
		require.Nil(t, m.requestHistory())
	})
	t.Run("visible rows before cut", func(t *testing.T) {
		m := rewindWindow(t, page)
		m.st, _ = state.Reduce(m.st, core.UserMessage{ID: "later", Text: "later"})
		require.Nil(t, applyRewind(t, &m, "later"))
		assert.Contains(t, ansi.Strip(m.View().Content), "λ needle")
	})
	t.Run("detailed mode", func(t *testing.T) {
		m := rewindWindow(t, page)
		m.st.Details = true
		require.Nil(t, applyRewind(t, &m, fmt.Sprintf("m%d", HistoryPageSize+1)))
		assert.Contains(t, ansi.Strip(m.View().Content), "went back")
	})
	for _, action := range []string{"continue", "end", "submit", "clear", "switch", "error", "live"} {
		t.Run(action, func(t *testing.T) {
			m := rewindWindow(t, page)
			read := applyRewind(t, &m, fmt.Sprintf("m%d", HistoryPageSize+1))
			require.NotNil(t, read)
			first := read().(olderMsg)
			require.NoError(t, first.err)
			// A page with only hidden rows must not end the request.
			first.prepared, first.err = state.PrepareHistory(t.Context(), m.st.Now, "", state.HistoryLoaded{SessionID: "page", Runs: []session.LoadedRun{hiddenRewindRun()}, OlderRuns: first.page.Older.Len()})
			require.NoError(t, first.err)
			switch action {
			case "end":
				pageUpdate(&m, term.KeyPressMsg{Code: term.KeyEnd})
			case "submit":
				m.composer.SetValue("follow up")
				pageUpdate(&m, term.KeyPressMsg{Code: term.KeyEnter})
			case "clear":
				m.composer.SetValue("/clear")
				pageUpdate(&m, term.KeyPressMsg{Code: term.KeyEnter})
			case "switch":
				openLinkSession(t, &m, "other", t.TempDir(), pagedRun("new", 1))
			case "error":
				first.err = errors.New("unavailable")
			case "live":
				m.st, _ = state.Reduce(m.st, core.UserMessage{ID: "fresh", Text: "fresh"})
				m.st, _ = state.Reduce(m.st, state.MousePress{At: state.TextPos{Key: "msg:fresh", Line: 2, Col: 2}})
				m.st, _ = state.Reduce(m.st, state.MouseDrag{At: state.TextPos{Key: "msg:fresh", Line: 2, Col: 6}})
				m.st, _ = state.Reduce(m.st, state.MouseRelease{})
			}
			next, again := m.Update(first)
			m = next.(Model)
			if action == "continue" {
				require.NotNil(t, again)
				pageUpdate(&m, again())
				assert.Contains(t, ansi.Strip(m.View().Content), "λ needle 0")
				assert.Zero(t, m.st.OlderRuns)
			}
			assert.Nil(t, m.pages.active)
			assert.Nil(t, m.requestHistory())
			assert.False(t, m.st.Pinned())
			if action == "live" {
				start, end, ok := m.st.SelectedRange()
				require.True(t, ok)
				assert.Equal(t, "msg:fresh", start.Key)
				assert.Equal(t, 6, end.Col)
			}
			if action == "clear" || action == "switch" {
				_, present := m.st.Item("run:hidden")
				assert.False(t, present)
			}
		})
	}
}
