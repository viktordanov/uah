package bubble

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/internal/tui/state"
	"github.com/viktordanov/uah/internal/tui/term"
)

func TestApprovalScrollWithClippedHeader(t *testing.T) {
	m, _ := pageWindow(t, 60)
	m.st.Details = true
	pageUpdate(m, term.WindowSizeMsg{Width: 80, Height: 12})
	m.st, _ = state.Reduce(m.st, core.RunStarted{RunID: "live", At: m.st.Now})
	m.st, _ = state.Reduce(m.st, session.ApprovalRequested{ID: "command", Command: "git status"})
	v := m.View()
	v.OnDraw()
	require.Contains(t, v.Content, "run live")
	pageUpdate(m, term.MouseWheelMsg{Button: term.MouseWheelUp})
	require.Equal(t, wheelLines, m.st.Scroll, "only the header was clipped")
}

func TestApprovalHiddenByActivity(t *testing.T) {
	m, _ := pageWindow(t, 60)
	pageUpdate(m, term.WindowSizeMsg{Width: 80, Height: 16})
	m.st, _ = state.Reduce(m.st, core.RunStarted{RunID: "live", At: m.st.Now})
	m.st, _ = state.Reduce(m.st, session.ApprovalRequested{
		ID: "desktop", ComputerUse: true, Command: "click", Justification: "test",
		ComputerAccess: approval.ComputerAccess{ID: "com.example", Session: true, Always: true},
	})
	m.View().OnDraw()
	pageUpdate(m, term.MouseWheelMsg{Button: term.MouseWheelUp})
	require.False(t, m.st.Pinned())
	pageUpdate(m, term.WindowSizeMsg{Width: 80, Height: 18})
	pageUpdate(m, term.MouseWheelMsg{Button: term.MouseWheelUp})
	require.Equal(t, wheelLines, m.st.Scroll)
}

func TestFullApprovalSuspendsTranscriptScroll(t *testing.T) {
	for _, count := range []int{2, 60} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			m, older := pageWindow(t, count)
			pageUpdate(m, term.WindowSizeMsg{Width: 80, Height: 24})
			pageUpdate(m, term.KeyPressMsg{Code: term.KeyPgUp})
			pageUpdate(m, term.KeyPressMsg{Code: term.KeyPgUp})
			require.True(t, m.st.Pinned())
			literal := strings.Repeat("x", 2048)
			m.st, _ = state.Reduce(m.st, session.ApprovalRequested{
				ID: "grant", Command: "echo " + literal, ProposedPrefix: []string{"echo", literal},
			})
			m.View().OnDraw()
			pageUpdate(m, term.MouseWheelMsg{Button: term.MouseWheelUp})
			require.False(t, m.st.Pinned(), "wheel must not revive the previous anchor or queue history")
			pageUpdate(m, older)
			require.Zero(t, m.st.PendingScroll)
			m.st, _ = state.Reduce(m.st, session.ApprovalResolved{ID: "grant"})
			require.False(t, m.st.Pinned())
			m.st, _ = state.Reduce(m.st, session.ApprovalRequested{ID: "inline", Command: "git status"})
			pageUpdate(m, term.MouseWheelMsg{Button: term.MouseWheelUp})
			require.Equal(t, wheelLines, m.st.Scroll, "an inline approval leaves the transcript scrollable")
		})
	}
}

func scrollOverlay(t *testing.T, m *Model, command string) {
	t.Helper()
	m.composer.SetValue(command)
	pageUpdate(m, term.KeyPressMsg{Code: term.KeyEnter})
	if command == "/rewind" {
		require.NotNil(t, m.st.Backtrack)
	} else {
		require.NotNil(t, m.st.Find)
	}
	m.View()
}

// A wheel step at the loaded top cannot turn into a delayed three-row
// jump when a search or rewind closes and the previous page arrives.
func TestWheelAtTopOfDeferredHistory(t *testing.T) {
	for _, command := range []string{"/search", "/search older", "/rewind"} {
		t.Run(command, func(t *testing.T) {
			m, older := pageWindow(t, 20)
			m.st.Details = true
			m.st, _ = state.Reduce(m.st, state.ScrollBy{Lines: 1 << 20})
			m.View()
			limit := m.cache.MaxScroll()
			require.Positive(t, limit)
			m.st, _ = state.Reduce(m.st, state.ScrollToBottom{})
			m.st, _ = state.Reduce(m.st, state.ScrollBy{Lines: limit})
			*m = m.anchor()
			pin := m.st.Anchor
			require.Zero(t, m.st.PendingScroll)
			scrollOverlay(t, m, command)
			if m.st.Backtrack != nil {
				for range 19 {
					pageUpdate(m, term.KeyPressMsg{Code: term.KeyUp})
				}
				require.Equal(t, "msg:tail-00", m.st.Backtrack.Key)
				m.View()
			}
			require.GreaterOrEqual(t, m.cache.MaxScroll(), 0)
			pageUpdate(m, term.MouseWheelMsg{Button: term.MouseWheelUp})
			pageUpdate(m, term.KeyPressMsg{Code: 'c', Mod: term.ModCtrl})
			require.Nil(t, m.st.Find)
			require.Nil(t, m.st.Backtrack)
			assert.Zero(t, m.st.PendingScroll)
			pageUpdate(m, older)
			assert.Equal(t, pin, m.st.Anchor)
		})
	}
}

// A match can appear anywhere. Even while the result is loading the
// wheel must not edit the window to which cancelling returns.
func TestWheelSearchReturn(t *testing.T) {
	for _, stay := range []bool{false, true} {
		t.Run(fmt.Sprintf("stay=%t", stay), func(t *testing.T) {
			m, older := pageWindow(t, 24)
			pageUpdate(m, term.KeyPressMsg{Code: term.KeyPgUp})
			before := m.st.Anchor
			require.NotEmpty(t, before)
			scrollOverlay(t, m, "/search tail-09")
			require.True(t, m.st.Find.Searching)
			wheel := func() {
				t.Helper()
				pageUpdate(m, term.MouseWheelMsg{Button: term.MouseWheelDown})
				assert.Equal(t, before, m.st.Anchor)
				pageUpdate(m, term.MouseWheelMsg{Button: term.MouseWheelUp})
				assert.Equal(t, before, m.st.Anchor)
			}
			wheel()
			next, find := m.Update(older)
			*m = next.(Model)
			require.NotNil(t, find)
			pageUpdate(m, find())
			require.Equal(t, "msg:tail-09", m.st.Find.Key())
			m.View()
			match, _ := m.cache.Anchor()
			require.NotEqual(t, before, match)
			require.Equal(t, -1, m.cache.MaxScroll())
			wheel()
			if stay {
				pageUpdate(m, term.KeyPressMsg{Code: term.KeyEnter})
				pageUpdate(m, term.KeyPressMsg{Code: term.KeyEnter})
				require.Equal(t, match, m.st.Anchor)
			} else {
				pageUpdate(m, term.KeyPressMsg{Code: 'c', Mod: term.ModCtrl})
				require.Equal(t, before, m.st.Anchor)
			}
			require.Nil(t, m.st.Find)
		})
	}
}

func TestDragWithinSearchAndRewind(t *testing.T) {
	for _, command := range []string{"/search", "/rewind"} {
		t.Run(command, func(t *testing.T) {
			m, _ := pageWindow(t, 20)
			scrollOverlay(t, m, command)
			pageUpdate(m, term.MouseClickMsg{X: 50, Y: 18, Button: term.MouseLeft})
			pageUpdate(m, term.MouseMotionMsg{X: 0, Y: 0, Button: term.MouseLeft})
			require.NotNil(t, m.st.Selection)
			head := m.st.Selection.Head
			require.NotEqual(t, m.st.Selection.Anchor, head)
			assert.False(t, m.edgeTicking)
			pageUpdate(m, edgeMsg{})
			pageUpdate(m, term.MouseWheelMsg{X: 0, Y: 10, Button: term.MouseWheelUp})
			assert.Equal(t, head, m.st.Selection.Head)
			require.Contains(t, releaseDrag(t, m), "tail-")
			pageUpdate(m, term.KeyPressMsg{Code: 'c', Mod: term.ModCtrl})
			require.Zero(t, m.st.Scroll)
			require.False(t, m.st.Pinned())
		})
	}
}

// Page latency must not decide whether a scroll still waiting for its
// rows takes effect. The position reached before the overlay stays pinned.
func TestScrollQueueOnOverlay(t *testing.T) {
	for _, command := range []string{"/search", "/rewind"} {
		for _, stepping := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/stepping=%t", command, stepping), func(t *testing.T) {
				m, older := pageWindow(t, 1)
				pageUpdate(m, term.KeyPressMsg{Code: term.KeyPgUp})
				var delayed term.Msg = older
				if stepping {
					older.page.Runs = []session.LoadedRun{pagedRun("older", 100)}
					for range 2 {
						pageUpdate(m, term.KeyPressMsg{Code: term.KeyPgUp})
					}
					next, step := m.Update(older)
					*m = next.(Model)
					require.NotNil(t, step)
					delayed = step()
				}
				require.Positive(t, m.st.PendingScroll)
				pin := m.st.Anchor
				scrollOverlay(t, m, command)
				assert.Zero(t, m.st.PendingScroll)
				pageUpdate(m, term.KeyPressMsg{Code: 'c', Mod: term.ModCtrl})
				pageUpdate(m, delayed)
				if stepping {
					require.Equal(t, pin, m.st.Anchor)
				} else {
					require.False(t, m.st.Pinned(), "the recent page fit on screen")
				}
			})
		}
	}
}

func TestScrollQueueWithOtherViews(t *testing.T) {
	for _, view := range []string{"picker", "peek", "agent"} {
		t.Run(view, func(t *testing.T) {
			m, older := pageWindow(t, 1)
			pageUpdate(m, term.KeyPressMsg{Code: term.KeyPgUp})
			require.Positive(t, m.st.PendingScroll)
			switch view {
			case "picker":
				pageUpdate(m, state.SessionsLoaded{})
			case "peek":
				link := state.FileLink{Path: "fixture.go"}
				m.st.FileLinks = state.LinksPeek
				m.st, _ = state.Reduce(m.st, state.OpenLink{Link: link})
				pageUpdate(m, state.PeekLoaded{Link: link, Lines: make([]string, 100), Rows: 20})
				pageUpdate(m, term.MouseWheelMsg{Button: term.MouseWheelDown})
				require.Equal(t, wheelLines, m.st.Peek.Top)
			case "agent":
				m.st, _ = state.Reduce(m.st, state.AgentViewOpened{ID: "child", History: []session.LoadedRun{pagedRun("child", 20)}})
			}
			pageUpdate(m, term.MouseWheelMsg{Button: term.MouseWheelUp})
			assert.Zero(t, m.st.PendingScroll)
			pageUpdate(m, older)
			assert.Zero(t, m.st.Scroll)
			if view == "agent" {
				require.Equal(t, wheelLines, m.st.View.St.Scroll)
				// A question covers this view with the main transcript.
				ask := session.QuestionsAsked{ID: "q", Questions: []engine.Question{{ID: "q", Question: "Pick", Options: []engine.QuestionOption{{Label: "A"}}}}}
				pageUpdate(m, eventsMsg{gen: m.gen, events: []core.Event{ask}})
				require.False(t, m.st.ViewShown())
				pageUpdate(m, term.MouseWheelMsg{Button: term.MouseWheelUp})
				require.Equal(t, wheelLines, m.st.Scroll)
				require.Equal(t, wheelLines, m.st.View.St.Scroll)
			}
		})
	}
}

// The picker can finish opening after a drag starts. A release delivered
// to the picker cannot leave a hidden selection dragging after it closes.
func TestDragInterruptedByView(t *testing.T) {
	for _, view := range []string{"picker", "peek", "agent"} {
		t.Run(view, func(t *testing.T) {
			m, _ := pageWindow(t, 20)
			m.View()
			beginEdgeDrag(t, m, false)
			closeKey := term.KeyPressMsg{Code: term.KeyEscape}
			switch view {
			case "picker":
				pageUpdate(m, state.SessionsLoaded{})
			case "peek":
				m.st.FileLinks = state.LinksPeek
				m.st, _ = state.Reduce(m.st, state.OpenLink{Link: state.FileLink{Path: "fixture.go"}})
			case "agent":
				m.st, _ = state.Reduce(m.st, state.AgentViewOpened{ID: "child"})
				closeKey = term.KeyPressMsg{Code: 'o', Mod: term.ModCtrl}
			}
			pageUpdate(m, term.MouseReleaseMsg{X: 0, Y: 0, Button: term.MouseLeft})
			pageUpdate(m, closeKey)
			require.Equal(t, state.ModeChat, m.st.Mode)
			require.Nil(t, m.st.Peek)
			require.Nil(t, m.st.View)
			pageUpdate(m, edgeMsg{})
			pageUpdate(m, term.MouseMotionMsg{X: 1, Y: 0})
			require.False(t, m.edgeTicking)
			require.Nil(t, m.st.Selection)
			require.False(t, m.st.Pinned())
		})
	}
}

func TestScrollControlsUnderSearch(t *testing.T) {
	m, _ := pageWindow(t, 20)
	pageUpdate(m, term.KeyPressMsg{Code: term.KeyPgUp})
	pageUpdate(m, eventsMsg{gen: m.gen, events: []core.Event{session.Notice{Level: session.LevelInfo, Message: "new output"}}})
	require.True(t, m.st.NewBelow)
	require.Contains(t, m.View().Content, "New activity")
	pin := m.st.Anchor
	scrollOverlay(t, m, "/search")
	frame := m.View().Content
	require.NotContains(t, frame, "New activity")
	require.NotContains(t, frame, "scrolled up · end returns")
	pageUpdate(m, term.KeyPressMsg{Code: 'c', Mod: term.ModCtrl})
	require.Equal(t, pin, m.st.Anchor)
	require.Contains(t, m.View().Content, "New activity")
}

// A scroll read can finish after an empty search takes the keyboard.
// The first query must retry the same cursor and keep typing out of the draft.
func TestPageFailurePreservesIdleSearch(t *testing.T) {
	page := singleMessagePages(t, "page", 2)
	for _, command := range []string{"/search", "/search n"} {
		t.Run(command, func(t *testing.T) {
			m := rewindWindow(t, page)
			next, read := m.Update(term.KeyPressMsg{Code: term.KeyPgUp})
			m = next.(Model)
			require.NotNil(t, m.pages.active)
			require.False(t, m.pages.active.search)
			scrollOverlay(t, &m, command)
			if m.st.Find.Searching {
				pageUpdate(&m, term.KeyPressMsg{Code: term.KeyBackspace})
			}
			require.False(t, m.st.Find.Searching)
			hint := m.st.Status
			m.pages.active.cancel() // fail the pending scroll read deterministically
			failed := read().(olderMsg)
			require.Error(t, failed.err)
			pageUpdate(&m, failed)
			assert.Nil(t, m.pages.active, "wait for explicit input to retry")
			assert.Same(t, page.Older, m.pages.older)
			assert.Equal(t, hint, m.st.Status)
			require.NotNil(t, m.st.Toast)
			assert.Contains(t, m.st.Toast.Text, "retry")

			next, retry := m.Update(term.KeyPressMsg{Code: 'n', Text: "n"})
			m = next.(Model)
			assert.Empty(t, m.Draft())
			require.NotNil(t, m.st.Find)
			require.Equal(t, "n", m.st.Find.Query)
			require.NotNil(t, m.pages.active)
			require.True(t, m.pages.active.search)
			pageUpdate(&m, failed) // stale result cannot cancel the retry
			next, find := m.Update(retry())
			m = next.(Model)
			require.NotNil(t, find)
			pageUpdate(&m, find())
			require.NotNil(t, m.st.Find)
			assert.Equal(t, []string{"msg:m0", "msg:m1"}, m.st.Find.Keys)
			assert.False(t, m.st.Find.Searching)
			assert.Nil(t, m.st.Toast)
			assert.False(t, m.pages.retry)
		})
	}
}
