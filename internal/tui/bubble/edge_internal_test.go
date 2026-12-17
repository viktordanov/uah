package bubble

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/internal/tui/state"
	"github.com/viktordanov/uah/internal/tui/term"
)

// In detailed mode a running agent occupies two rows. It contributes
// one estimated row when more than 64 items follow the bottom anchor.
// Moving up one row across that seam leaves the reported distance at 65.
func dragWindow(t *testing.T, down bool) (*Model, olderMsg) {
	t.Helper()
	m, older := pageWindow(t, 1)
	m.st.Details = true
	var batch []core.Event
	for i := range 112 {
		batch = append(batch, session.Notice{Level: session.LevelInfo, Message: fmt.Sprintf("row %03d", i)})
	}
	batch = append(batch, engine.AgentUpdated{ID: "child", Nickname: "Ada", State: engine.AgentRunning, Started: m.st.Now})
	pageUpdate(m, eventsMsg{gen: m.gen, events: batch})
	for range 3 {
		pageUpdate(m, term.KeyPressMsg{Code: term.KeyPgUp})
	}
	for range 5 {
		pageUpdate(m, term.KeyPressMsg{Code: term.KeyUp, Mod: term.ModShift})
	}
	if down {
		pageUpdate(m, term.KeyPressMsg{Code: term.KeyUp, Mod: term.ModShift})
	}
	require.Equal(t, 65, m.st.Scroll)

	return m, older
}

func beginEdgeDrag(t *testing.T, m *Model, down bool) int {
	t.Helper()
	x, y, startX, step := 0, 0, 40, -1
	if down {
		x, startX, step = 40, 0, 1
	}
	for y < m.h && m.cache.Edge(y) != step {
		y++
	}
	require.Equal(t, step, m.cache.Edge(y))
	pageUpdate(m, term.MouseClickMsg{X: startX, Y: 10, Button: term.MouseLeft})
	pageUpdate(m, term.MouseMotionMsg{X: x, Y: y, Button: term.MouseLeft})
	require.True(t, m.edgeTicking)
	require.NotNil(t, m.st.Selection)

	return step
}

// Drive the release's in-process commands with a fake clipboard. No
// terminal receives the OSC 52 message.
func releaseDrag(t *testing.T, m *Model) string {
	t.Helper()
	var copied string
	m.deps.CopyText = func(_ context.Context, text string) error { copied = text; return nil }
	next, cmd := m.Update(term.MouseReleaseMsg{X: m.pointer.x, Y: m.pointer.y, Button: term.MouseLeft})
	*m = next.(Model)
	var run func(term.Cmd)
	run = func(c term.Cmd) {
		if batch, ok := c().(term.BatchMsg); ok {
			for _, child := range batch {
				run(child)
			}
		}
	}
	require.NotNil(t, cmd)
	run(cmd)
	require.NotEmpty(t, copied)

	return copied
}

func TestEdgeDragAcrossTailEstimate(t *testing.T) {
	for _, down := range []bool{false, true} {
		t.Run(fmt.Sprintf("down=%t", down), func(t *testing.T) {
			m, _ := dragWindow(t, down)
			step := beginEdgeDrag(t, m, down)
			pressed := m.st.Selection.Anchor
			start := m.st.Order(m.st.Anchor.Key)
			for i := 1; i <= 2; i++ {
				before := m.st.Selection.Head
				pageUpdate(m, edgeMsg{})
				require.Equal(t, start+step*i, m.st.Order(m.st.Anchor.Key))
				if i == 1 {
					require.Equal(t, 65, m.st.Scroll, "one row moved without changing the estimated distance")
				}
				head, _, ok := m.cache.At(m.pointer.x, m.pointer.y, true)
				require.True(t, ok)
				require.NotEqual(t, before, head)
				require.Equal(t, head, m.st.Selection.Head)
				require.Equal(t, pressed, m.st.Selection.Anchor)
				require.True(t, m.edgeTicking, "holding the pointer must extend the drag again")
			}
			first, last, _ := m.st.SelectedRange()
			var rows []string
			for i := m.st.Order(first.Key); i <= m.st.Order(last.Key); i++ {
				rows = append(rows, m.st.Items[i].Text)
			}
			require.Equal(t, strings.Join(rows, "\n"), releaseDrag(t, m))
			end := m.st.Anchor
			pageUpdate(m, edgeMsg{}) // already scheduled before the release
			require.False(t, m.edgeTicking)
			require.Equal(t, end, m.st.Anchor)
		})
	}
}

func TestEdgeDragHeldAcrossPages(t *testing.T) {
	m, older := dragWindow(t, false)
	m.st.OlderRuns = 2
	beginEdgeDrag(t, m, false)
	start := m.st.Selection.Anchor
	walkToTop := func() {
		t.Helper()
		require.True(t, m.edgeTicking)
		for n := 0; m.edgeTicking; n++ {
			require.Less(t, n, 128)
			pageUpdate(m, edgeMsg{})
			at, _, ok := m.cache.At(m.pointer.x, m.pointer.y, true)
			require.True(t, ok)
			require.Equal(t, at, m.st.Selection.Head)
			require.Equal(t, start, m.st.Selection.Anchor)
		}
		require.GreaterOrEqual(t, m.cache.MaxScroll(), 0)
	}
	walkToTop()
	require.Equal(t, 1, m.st.PendingScroll)
	next, _ := m.moveHistory(state.HistoryPrepended{Runs: []session.LoadedRun{pagedRun("middle", 2)}, Remaining: 1})
	*m = next.(Model).anchor()
	walkToTop()
	require.Equal(t, 1, m.st.PendingScroll)
	older.page.Runs = []session.LoadedRun{pagedRun("oldest", 2)}
	pageUpdate(m, older)
	walkToTop()
	require.Zero(t, m.st.PendingScroll)
	copied := releaseDrag(t, m)
	for _, text := range []string{"oldest-00", "oldest-01", "middle-00", "middle-01", "tail-00", "row 000", m.st.Items[m.st.Order(start.Key)].Text} {
		require.Equal(t, 1, strings.Count(copied, text), "%q in %q", text, copied)
	}
}

func TestEdgeDragStopsAtLastLine(t *testing.T) {
	m, _ := dragWindow(t, true)
	pageUpdate(m, term.KeyPressMsg{Code: term.KeyEnd})
	pageUpdate(m, term.KeyPressMsg{Code: term.KeyUp, Mod: term.ModShift})
	require.Equal(t, 1, m.st.Scroll)
	before := m.st.Anchor
	beginEdgeDrag(t, m, true)
	pageUpdate(m, edgeMsg{})
	require.Equal(t, before.Key, m.st.Anchor.Key)
	require.Equal(t, before.Line+1, m.st.Anchor.Line)
	require.Equal(t, m.st.Anchor.Line, m.st.Selection.Head.Line)
	require.True(t, m.edgeTicking)
	pageUpdate(m, edgeMsg{})
	require.False(t, m.edgeTicking)
	require.Zero(t, m.st.Scroll)
}

// A search can put the first item on screen while the original window
// follows the end. A wheel step clamped there must leave that window
// alone. Enter still adopts the exact row shown in the search.
func TestWheelAtTopOfSearch(t *testing.T) {
	for _, stay := range []bool{false, true} {
		t.Run(fmt.Sprintf("stay=%t", stay), func(t *testing.T) {
			m, older := pageWindow(t, 70)
			pageUpdate(m, older)
			m.st.Details = true
			m.st.Find = &state.TranscriptSearch{Query: "older-00", Keys: []string{"msg:older-00"}, Browsing: true}
			m.View()
			require.Positive(t, m.cache.MaxScroll())
			require.Zero(t, m.st.Scroll)
			shown, _ := m.cache.Anchor()
			pageUpdate(m, term.MouseWheelMsg{Button: term.MouseWheelUp})
			if stay {
				pageUpdate(m, term.KeyPressMsg{Code: term.KeyEnter})
				require.Nil(t, m.st.Find)
				require.Equal(t, shown, m.st.Anchor)
				pageUpdate(m, term.KeyPressMsg{Code: term.KeyDown, Mod: term.ModShift})
				require.Equal(t, -1, m.cache.MaxScroll())
			} else {
				pageUpdate(m, term.KeyPressMsg{Code: 'c', Mod: term.ModCtrl})
				require.Nil(t, m.st.Find)
				require.False(t, m.st.Pinned())
				require.Zero(t, m.st.Scroll)
			}
		})
	}
}
