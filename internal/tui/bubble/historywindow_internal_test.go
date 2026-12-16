package bubble

import (
	"fmt"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/internal/tui/state"
	"github.com/viktordanov/uah/internal/tui/term"
)

const archiveCount = 8*HistoryPageSize + 4

// Drive real cursor reads to completion, including scroll continuations.
// A new command with no progress must fail a test rather than spin.
type archiveWindow struct {
	Model
	t *testing.T
}

func openArchive(t *testing.T, page session.HistoryPage) *archiveWindow {
	t.Helper()
	now := time.Unix(1_800_000_000, 0)
	m := New(t.Context(), Deps{Mouse: true, Now: func() time.Time { return now }})
	m.ticking = true
	pageUpdate(&m, term.WindowSizeMsg{Width: 100, Height: 30})
	m.st, _ = state.Reduce(m.st, state.HistoryLoaded{SessionID: "window", Runs: page.Runs, OlderRuns: page.Older.Len(), OlderStats: page.OlderStats})
	m.pages.reset(page.Older)
	return &archiveWindow{Model: m, t: t}
}

func (w *archiveWindow) drain(cmd term.Cmd) {
	w.t.Helper()
	for steps := 0; cmd != nil; steps++ {
		if steps > 128 {
			w.t.Fatalf("stuck at %v, pending %d, older %d", w.st.Anchor, w.st.PendingScroll, w.st.OlderRuns)
		}
		msg := cmd()
		if msg == nil {
			return
		}
		if batch, ok := msg.(term.BatchMsg); ok {
			for _, c := range batch {
				w.drain(c)
			}
			return
		}
		next, c := w.Update(msg)
		w.Model = next.(Model)
		cmd = c
	}
}

func (w *archiveWindow) act(intent any) {
	w.t.Helper()
	next, cmd := w.dispatch(intent)
	w.Model = next.(Model).anchor()
	w.drain(cmd)
	w.drain(w.requestHistory())
}

func (w *archiveWindow) press(code rune) {
	w.t.Helper()
	next, cmd := w.Update(term.KeyPressMsg{Code: code})
	w.Model = next.(Model)
	w.drain(cmd)
}

func TestPageWindowScrollMatchesEager(t *testing.T) {
	page := singleMessagePages(t, "window", archiveCount)
	paged := openArchive(t, page)
	all, err := page.Older.Previous(t.Context(), archiveCount)
	require.NoError(t, err)
	all.Runs = append(all.Runs, page.Runs...)
	eager := openArchive(t, all)
	for _, key := range []rune{term.KeyPgUp, term.KeyPgDown, term.KeyPgUp, term.KeyPgDown} {
		for i := range 64 {
			eager.press(key)
			paged.press(key)
			require.Equal(t, eager.View().Content, paged.View().Content, "key %d step %d at %v want %v", key, i, paged.st.Anchor, eager.st.Anchor)
			require.Zero(t, paged.st.PendingScroll)
		}
		require.True(t, paged.st.HasColdHistory())
		require.Less(t, len(paged.st.Items), len(eager.st.Items))
		require.Equal(t, eager.st.Totals, paged.st.Totals)
	}
}

func TestPageWindowSearchAndRewind(t *testing.T) {
	w := openArchive(t, singleMessagePages(t, "window", archiveCount))
	w.act(state.FindOpen{Query: "needle"})
	require.True(t, w.st.HasColdHistory())
	require.Len(t, w.st.Find.Keys, archiveCount)
	for i, key := range w.st.Find.Keys {
		require.Equal(t, fmt.Sprintf("msg:m%d", i), key)
	}
	w.act(state.FindMove{Delta: -archiveCount})
	require.Equal(t, "msg:m0", w.st.Find.Key())
	require.Contains(t, ansi.Strip(w.View().Content), "needle 0")
	w.act(state.FindCancel{})
	require.Contains(t, ansi.Strip(w.View().Content), "needle 259")
	w.act(state.FindOpen{Query: "NEEDLE 4"})
	require.Len(t, w.st.Find.Keys, 11)
	require.Equal(t, "msg:m49", w.st.Find.Key())
	require.Contains(t, ansi.Strip(w.View().Content), "needle 49")
	w.act(state.FindEsc{})
	require.Equal(t, "msg:m49", w.st.Backtrack.Key)
	w.act(state.BacktrackMove{Delta: 100})
	require.Equal(t, "msg:m149", w.st.Backtrack.Key)
	require.Contains(t, ansi.Strip(w.View().Content), "needle 149")
	var effects []state.Effect
	w.st, effects = state.Reduce(w.st, state.BacktrackSelect{})
	require.Contains(t, effects, state.EffRewind{ID: "m149"})
	w.act(engine.Rewound{MessageID: "m149"})
	w.act(state.FindOpen{Query: "needle"})
	require.Len(t, w.st.Find.Keys, 149)
	require.Equal(t, "msg:m148", w.st.Find.Key())
	w.act(state.FindMove{Delta: -148})
	require.Contains(t, ansi.Strip(w.View().Content), "needle 0")
}

func TestPageWindowBurstAndResize(t *testing.T) {
	page := singleMessagePages(t, "window", archiveCount)
	w := openArchive(t, page)
	all, err := page.Older.Previous(t.Context(), archiveCount)
	require.NoError(t, err)
	all.Runs = append(all.Runs, page.Runs...)
	eager := openArchive(t, all)
	w.act(state.FindOpen{Query: "needle"})
	w.act(state.FindCancel{})
	for _, code := range []rune{term.KeyPgUp, term.KeyPgDown} {
		var commands []term.Cmd
		for range 31 {
			eager.press(code)
			next, cmd := w.Update(term.KeyPressMsg{Code: code})
			w.Model = next.(Model)
			commands = append(commands, cmd)
		}
		for _, cmd := range commands {
			w.drain(cmd)
		}
		require.Equal(t, eager.st.Anchor, w.st.Anchor, "after burst %d", code)
		require.Equal(t, eager.View().Content, w.View().Content)
	}
	for _, window := range []*archiveWindow{eager, w} {
		window.act(state.ScrollToBottom{})
		next, cmd := window.Update(term.WindowSizeMsg{Width: 100, Height: 260})
		window.Model = next.(Model)
		window.drain(cmd)
	}
	require.Equal(t, eager.View().Content, w.View().Content)
}

func TestPageWindowIgnoresLateSearchAndRestore(t *testing.T) {
	w := openArchive(t, singleMessagePages(t, "window", archiveCount))
	w.act(state.FindOpen{Query: "needle"})
	w.act(state.FindCancel{})
	for range 25 {
		w.press(term.KeyPgUp)
	}
	before, anchor := w.View().Content, w.st.Anchor
	require.NotEmpty(t, anchor.Key)

	next, search := w.dispatch(state.FindOpen{Query: "needle 2"})
	w.Model = next.(Model)
	require.NotNil(t, search)
	w.act(state.FindOpen{Query: "needle"})
	require.Nil(t, search(), "a replaced worker must not search absent pages")

	w.st, _ = state.Reduce(w.st, state.FindMove{Delta: -archiveCount})
	held := w.requestHistory()
	require.NotNil(t, held)
	late := held()
	w.act(state.FindCancel{})
	pageUpdate(&w.Model, late)
	require.Nil(t, w.st.Find)
	require.Equal(t, anchor, w.st.Anchor)
	require.Equal(t, before, w.View().Content)
}
