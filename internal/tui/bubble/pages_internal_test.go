package bubble

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/run/core"
	"github.com/viktordanov/uah-core/run/harness"

	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/patch"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/internal/tui/state"
	"github.com/viktordanov/uah/internal/tui/term"
)

func pagedRun(id string, count int) session.LoadedRun {
	run := session.LoadedRun{Record: harness.RunRecord{Complete: true, Result: core.Result{
		Request: core.Request{RunID: id, SessionID: "page"}, Status: core.StatusOK,
	}}}
	for i := range count {
		key := fmt.Sprintf("%s-%02d", id, i)
		run.Events = append(run.Events, core.UserMessage{ID: key, Text: key})
	}

	return run
}

// Hold one real update-loop response until after the next key or drag.
// The fake-runner test covers the asynchronous read and session switch.
func pageWindow(t *testing.T, count int) (*Model, olderMsg) {
	t.Helper()
	m := New(t.Context(), Deps{Mouse: true})
	m.st, _ = state.Reduce(m.st, state.HistoryLoaded{SessionID: "page", Runs: []session.LoadedRun{pagedRun("tail", count)}, OlderRuns: 1})
	next, _ := m.Update(term.WindowSizeMsg{Width: 100, Height: 40})
	m = next.(Model)
	_, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	m.pages.active = &pageRequest{cancel: cancel}
	page := session.HistoryPage{Runs: []session.LoadedRun{pagedRun("older", 20)}}

	return &m, olderMsg{request: m.pages.active, gen: m.gen, page: page}
}

func pageUpdate(m *Model, msg term.Msg) {
	next, _ := m.Update(msg)
	*m = next.(Model)
}

func TestPageBoundaryPreservesStepAndDrag(t *testing.T) {
	for _, action := range []string{"page", "drag", "wheel"} {
		t.Run(action, func(t *testing.T) {
			m, older := pageWindow(t, 20)
			// Start exactly two rows below the loaded edge. The current
			// frame cannot know the limit until it walks those two rows.
			m.st, _ = state.Reduce(m.st, state.ScrollBy{Lines: 1 << 20})
			m.View()
			limit := m.cache.MaxScroll()
			require.Greater(t, limit, 2)
			m.st, _ = state.Reduce(m.st, state.ScrollToBottom{})
			m.st, _ = state.Reduce(m.st, state.ScrollBy{Lines: limit - 2})
			*m = m.anchor()
			require.Equal(t, -1, m.cache.MaxScroll())
			first, _, ok := m.cache.At(0, 0, true)
			require.True(t, ok)

			var anchor state.TextPos
			if action == "drag" {
				pageUpdate(m, term.MouseClickMsg{X: 4, Y: 15, Button: term.MouseLeft})
				pageUpdate(m, term.MouseMotionMsg{X: 5, Y: 3, Button: term.MouseLeft})
				require.NotNil(t, m.st.Selection)
				anchor = m.st.Selection.Anchor
			}
			step := 20
			if action == "wheel" {
				step = 3
				pageUpdate(m, term.MouseWheelMsg{Button: term.MouseWheelUp})
			} else {
				pageUpdate(m, term.KeyPressMsg{Code: term.KeyPgUp})
			}
			require.Equal(t, step-2, m.st.PendingScroll)
			require.Equal(t, limit, m.st.Scroll)
			pageUpdate(m, older)
			require.Zero(t, m.st.PendingScroll)
			at, _, ok := m.cache.At(0, step, true)
			require.True(t, ok)
			assert.Equal(t, first, at, "the previous top row moved by the full step")
			if action == "drag" {
				require.NotNil(t, m.st.Selection)
				assert.Equal(t, anchor, m.st.Selection.Anchor)
				head, _, ok := m.cache.At(5, 3, true)
				require.True(t, ok)
				assert.Equal(t, head, m.st.Selection.Head)
				assert.Contains(t, head.Key, "older")
			}
		})
	}
}

func TestPageMovementCanceledAtBottom(t *testing.T) {
	for _, action := range []string{"submit", "steer", "end", "down"} {
		t.Run(action, func(t *testing.T) {
			m, older := pageWindow(t, 1)
			pageUpdate(m, term.KeyPressMsg{Code: term.KeyPgUp})
			require.Zero(t, m.st.Scroll, "the recent page fits in one frame")
			require.Equal(t, 20, m.st.PendingScroll, "padding is not extra movement")
			require.True(t, m.st.Pinned())
			switch action {
			case "submit":
				m.composer.SetValue("follow this message")
				pageUpdate(m, term.KeyPressMsg{Code: term.KeyEnter})
			case "steer":
				next, _ := m.dispatch(state.Steer{Text: "follow the new direction"})
				*m = next.(Model)
			case "end":
				pageUpdate(m, term.KeyPressMsg{Code: term.KeyEnd})
			case "down":
				pageUpdate(m, term.MouseWheelMsg{Button: term.MouseWheelDown})
			}
			require.Zero(t, m.st.PendingScroll)
			pageUpdate(m, older)
			require.Zero(t, m.st.OlderRuns, "the older rows still loaded")
			assert.False(t, m.st.Pinned())
			assert.Empty(t, m.st.Anchor)
		})
	}
}

func TestPageBoundaryWithOneTranscriptRow(t *testing.T) {
	m, older := pageWindow(t, 90)
	m.composer.SetValue(strings.Repeat("draft\n", 7) + "draft")
	pageUpdate(m, term.WindowSizeMsg{Width: 100, Height: 13})
	m.st, _ = state.Reduce(m.st, state.ScrollBy{Lines: 1 << 20})
	m.View()
	top, distance := m.cache.Anchor()
	require.Positive(t, distance)
	require.Equal(t, "msg:tail-00", top.Key)
	require.Zero(t, top.Line, "the composer leaves one visible transcript row")
	m.st, _ = state.Reduce(m.st, state.Anchored{At: top, Scroll: distance, Width: m.w})
	m.st, _ = state.Reduce(m.st, state.ScrollBy{Lines: -2})
	*m = m.anchor()
	require.Equal(t, -1, m.cache.MaxScroll())
	pageUpdate(m, term.KeyPressMsg{Code: term.KeyPgUp})
	require.Equal(t, 4, m.st.PendingScroll, "a six-row step must walk real rows")
	pageUpdate(m, older)
	assert.Zero(t, m.st.PendingScroll)
	assert.Contains(t, m.st.Anchor.Key, "older")
}

func TestPageBoundaryKeepsRepeatedInput(t *testing.T) {
	for _, presses := range []int{3, 14} {
		t.Run(fmt.Sprint(presses), func(t *testing.T) {
			// Compare with identical key presses after the read has finished.
			move := func(delay bool) state.TextPos {
				m, older := pageWindow(t, 20)
				older.page.Runs = []session.LoadedRun{pagedRun("older", 100)}
				m.st, _ = state.Reduce(m.st, state.ScrollBy{Lines: 1 << 20})
				m.View()
				limit := m.cache.MaxScroll()
				require.Positive(t, limit)
				m.st, _ = state.Reduce(m.st, state.ScrollToBottom{})
				m.st, _ = state.Reduce(m.st, state.ScrollBy{Lines: limit})
				*m = m.anchor()
				if !delay {
					pageUpdate(m, older)
				}
				for range presses {
					pageUpdate(m, term.KeyPressMsg{Code: term.KeyPgUp})
				}
				if delay {
					assert.Equal(t, presses*20, m.st.PendingScroll)
					next, cmd := m.Update(older)
					*m = next.(Model)
					for i := 0; cmd != nil; i++ {
						require.Less(t, i, presses)
						next, cmd = m.Update(cmd())
						*m = next.(Model)
					}
				}
				assert.Zero(t, m.st.PendingScroll)
				return m.st.Anchor
			}
			assert.Equal(t, move(false), move(true), "disk latency changed the requested row")
		})
	}
}

func TestPageBoundaryKeepsInputAcrossSmallPages(t *testing.T) {
	m, older := pageWindow(t, 20)
	older.page.Runs = []session.LoadedRun{pagedRun("oldest", 100)}
	m.st.OlderRuns = 2
	m.st, _ = state.Reduce(m.st, state.ScrollBy{Lines: 1 << 20})
	m.View()
	limit := m.cache.MaxScroll()
	m.st, _ = state.Reduce(m.st, state.ScrollToBottom{})
	m.st, _ = state.Reduce(m.st, state.ScrollBy{Lines: limit})
	*m = m.anchor()
	for range 3 {
		pageUpdate(m, term.KeyPressMsg{Code: term.KeyPgUp})
	}
	pageUpdate(m, term.MouseWheelMsg{Button: term.MouseWheelUp})
	require.Equal(t, 63, m.st.PendingScroll)
	// Eight newly available rows are shorter than a single page key.
	m.st, _ = state.Reduce(m.st, state.HistoryPrepended{Runs: []session.LoadedRun{pagedRun("middle", 2)}, Remaining: 1})
	*m = m.anchor()
	walked := m.st.Scroll - limit
	require.Positive(t, walked)
	require.Less(t, walked, 20)
	assert.Equal(t, 63-walked, m.st.PendingScroll)
	next, cmd := m.Update(older)
	*m = next.(Model)
	require.NotNil(t, cmd)
	require.Positive(t, m.st.PendingScroll)
	pageUpdate(m, cmd())
	assert.Zero(t, m.st.PendingScroll)
	assert.Equal(t, limit+63, m.st.Scroll)
}

func TestPageStepCanceledBeforeNextFrame(t *testing.T) {
	m, older := pageWindow(t, 1)
	older.page.Runs = []session.LoadedRun{pagedRun("older", 100)}
	for range 3 {
		pageUpdate(m, term.KeyPressMsg{Code: term.KeyPgUp})
	}
	next, cmd := m.Update(older)
	*m = next.(Model)
	require.NotNil(t, cmd)
	require.Positive(t, m.st.PendingScroll)
	pageUpdate(m, term.KeyPressMsg{Code: term.KeyEnd})
	pageUpdate(m, cmd())
	assert.False(t, m.st.Pinned())
	assert.Empty(t, m.st.Anchor)
}

// A compact patch is one estimated row until first drawn. More than
// 64 hidden turns keep it outside the renderer's exact tail.
func TestPageDownWalksFromAnchorPastTailEstimate(t *testing.T) {
	run := pagedRun("tail", 20)
	var lines []patch.DiffLine
	for i := range 12 {
		lines = append(lines, patch.DiffLine{Kind: "+", New: i + 1, Text: "added"})
	}
	run.Events = append(run.Events,
		core.ToolCalled{CallID: "edit", Name: "apply_patch"},
		engine.PatchApplied{CallID: "edit", Files: []patch.FileDiff{{Op: "add", Path: "notes.md", Added: 12, Hunks: []patch.DiffHunk{{Lines: lines}}}}},
		core.ToolFinished{CallID: "edit", OK: true},
	)
	for i := range 70 {
		run.Events = append(run.Events, core.TurnStarted{Turn: i + 1})
	}
	m := New(t.Context(), Deps{NoToolGroups: true}) // a multiline patch, initially estimated as one row
	m.st, _ = state.Reduce(m.st, state.HistoryLoaded{SessionID: "page", Runs: []session.LoadedRun{run}})
	pageUpdate(&m, term.WindowSizeMsg{Width: 100, Height: 16})
	at := state.TextPos{Key: "msg:tail-19", Line: 3}
	m.st, _ = state.Reduce(m.st, state.ScrollBy{Lines: 1})
	m.st, _ = state.Reduce(m.st, state.Anchored{At: at, Scroll: 1, Width: m.w, Height: m.h})
	m = m.anchor()
	require.Equal(t, at, m.st.Anchor)
	require.Positive(t, m.st.Scroll)
	require.Less(t, m.st.Scroll, m.h/2)
	pageUpdate(&m, term.KeyPressMsg{Code: term.KeyPgDown})
	require.Equal(t, state.TextPos{Key: "call:edit", Line: m.h/2 - 1}, m.st.Anchor)
	require.True(t, m.st.Pinned())
	for range 2 {
		pageUpdate(&m, term.KeyPressMsg{Code: term.KeyPgDown})
	}
	assert.False(t, m.st.Pinned())
	assert.Zero(t, m.st.Scroll)
}

// A press while a disk read is in flight is still a click. A previous
// drag's pointer, or its pending edge tick, cannot extend that click.
func TestPageArrivalDuringPress(t *testing.T) {
	for _, previous := range []bool{false, true} {
		t.Run(fmt.Sprintf("previous=%t", previous), func(t *testing.T) {
			m, older := pageWindow(t, 20)
			m.View()
			if previous {
				pageUpdate(m, term.MouseClickMsg{X: 4, Y: 16, Button: term.MouseLeft})
				pageUpdate(m, term.MouseMotionMsg{X: 3, Y: 0, Button: term.MouseLeft})
				require.True(t, m.edgeTicking)
				pageUpdate(m, term.MouseReleaseMsg{X: 3, Y: 0, Button: term.MouseLeft})
			}
			for i := 0; i < 6 && m.st.PendingScroll == 0; i++ {
				pageUpdate(m, term.KeyPressMsg{Code: term.KeyPgUp})
			}
			require.Positive(t, m.st.PendingScroll)
			m.View()
			pageUpdate(m, term.MouseClickMsg{X: 4, Y: 15, Button: term.MouseLeft})
			require.NotNil(t, m.st.Selection)
			anchor := m.st.Selection.Anchor
			require.Equal(t, anchor, m.st.Selection.Head)
			pageUpdate(m, older)
			if previous {
				pageUpdate(m, edgeMsg{})
			}
			require.NotNil(t, m.st.Selection)
			assert.Equal(t, anchor, m.st.Selection.Head)
			assert.False(t, m.edgeTicking)
			pageUpdate(m, term.MouseReleaseMsg{X: 4, Y: 15, Button: term.MouseLeft})
			require.Nil(t, m.st.Selection)
		})
	}
}

// An edge timer belongs to the drag. Page and wheel steps still belong
// to the user if a click or a selection finishes during a disk read.
func TestPageReleaseKeepsExplicitMovement(t *testing.T) {
	for _, tc := range []struct {
		name                    string
		clicks                  int
		drag, edge, wheel, pgup bool
	}{
		{"click", 1, false, false, false, true},
		{"double click", 2, false, false, false, true},
		{"triple click", 3, false, false, true, false},
		{"ordinary drag", 1, true, false, false, true},
		{"edge only", 1, true, true, false, false},
		{"mixed", 1, true, true, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, older := pageWindow(t, 20)
			m.st, _ = state.Reduce(m.st, state.ScrollBy{Lines: 1 << 20})
			m.View()
			limit := m.cache.MaxScroll()
			m.st, _ = state.Reduce(m.st, state.ScrollToBottom{})
			m.st, _ = state.Reduce(m.st, state.ScrollBy{Lines: limit})
			*m = m.anchor()
			now := m.st.Now
			m.deps.Now = func() time.Time { return now } // double and triple clicks use one clock tick
			want := 0
			if tc.pgup {
				pageUpdate(m, term.KeyPressMsg{Code: term.KeyPgUp})
				want += m.h / 2
			}
			if tc.wheel && !tc.drag {
				pageUpdate(m, term.MouseWheelMsg{Button: term.MouseWheelUp})
				want += wheelLines
			}
			for i := range tc.clicks {
				pageUpdate(m, term.MouseClickMsg{X: 4, Y: 10, Button: term.MouseLeft})
				require.NotNil(t, m.st.Selection)
				if i > 0 {
					require.NotEqual(t, m.st.Selection.Anchor, m.st.Selection.Head)
				}
				if tc.drag {
					y := 8
					if tc.edge {
						y = 0
					}
					pageUpdate(m, term.MouseMotionMsg{X: 5, Y: y, Button: term.MouseLeft})
					if tc.edge {
						pageUpdate(m, edgeMsg{})
						require.Equal(t, want+1, m.st.PendingScroll)
					}
					if tc.wheel {
						pageUpdate(m, term.MouseWheelMsg{X: 5, Y: 8, Button: term.MouseWheelUp})
						want += wheelLines
					}
				}
				pageUpdate(m, term.MouseReleaseMsg{X: 5, Y: 8, Button: term.MouseLeft})
				assert.Equal(t, want, m.st.PendingScroll)
			}
			pageUpdate(m, older)
			assert.Equal(t, limit+want, m.st.Scroll)
			assert.Zero(t, m.st.PendingScroll)
		})
	}
}

// The first page may be shorter than the keyboard movement while the
// pointer is still held. Retiring the drag's timer must preserve the
// unspent part of that key step even if the pointer reversed direction.
func TestPageReleaseAfterShortPage(t *testing.T) {
	for _, reverse := range []bool{false, true} {
		t.Run(fmt.Sprintf("reverse=%t", reverse), func(t *testing.T) {
			m, older := pageWindow(t, 20)
			m.st.OlderRuns = 2
			m.st, _ = state.Reduce(m.st, state.ScrollBy{Lines: 1 << 20})
			m.View()
			limit := m.cache.MaxScroll()
			m.st, _ = state.Reduce(m.st, state.ScrollToBottom{})
			m.st, _ = state.Reduce(m.st, state.ScrollBy{Lines: limit})
			*m = m.anchor()
			pageUpdate(m, term.KeyPressMsg{Code: term.KeyPgUp})
			pageUpdate(m, term.MouseClickMsg{X: 4, Y: 10, Button: term.MouseLeft})
			pageUpdate(m, term.MouseMotionMsg{X: 4, Y: -2, Button: term.MouseLeft})
			pageUpdate(m, edgeMsg{})
			require.Equal(t, 23, m.st.PendingScroll)
			m.st, _ = state.Reduce(m.st, state.HistoryPrepended{Runs: []session.LoadedRun{pagedRun("middle", 2)}, Remaining: 1})
			*m = m.anchor()
			walked := m.st.Scroll - limit
			require.Positive(t, walked)
			require.Less(t, walked, 20)
			require.Equal(t, 23-walked, m.st.PendingScroll)
			if reverse {
				pageUpdate(m, term.MouseMotionMsg{X: 4, Y: m.h, Button: term.MouseLeft})
				pageUpdate(m, edgeMsg{})
			}
			pageUpdate(m, term.MouseReleaseMsg{X: 4, Y: 0, Button: term.MouseLeft})
			require.Equal(t, 20-walked, m.st.PendingScroll)
			before := m.st.Scroll
			pageUpdate(m, older)
			assert.Equal(t, before+20-walked, m.st.Scroll)
			assert.Zero(t, m.st.PendingScroll)
		})
	}
}

// The pointer can leave the edge while the old page is still loading.
// This is still a drag. No release or reverse timer tick has occurred.
func TestApprovalHidesDeferredDrag(t *testing.T) {
	m, older := pageWindow(t, 20)
	m.st, _ = state.Reduce(m.st, session.ApprovalRequested{ID: "inline", Command: "git status"})
	m.st, _ = state.Reduce(m.st, state.ScrollBy{Lines: 1 << 20})
	m.View()
	limit := m.cache.MaxScroll()
	require.Positive(t, limit)
	m.st, _ = state.Reduce(m.st, state.ScrollToBottom{})
	m.st, _ = state.Reduce(m.st, state.ScrollBy{Lines: limit})
	*m = m.anchor()
	pageUpdate(m, term.MouseClickMsg{X: 4, Y: 16, Button: term.MouseLeft})
	pageUpdate(m, term.MouseMotionMsg{X: 4, Y: -2, Button: term.MouseLeft})
	pageUpdate(m, edgeMsg{})
	require.Positive(t, m.st.PendingScroll)
	at := m.st.Anchor
	pageUpdate(m, term.WindowSizeMsg{Width: 100, Height: 10})
	pageUpdate(m, older)
	require.Zero(t, m.st.OlderRuns, "keep the loaded history")
	pageUpdate(m, term.MouseReleaseMsg{Button: term.MouseLeft})
	pageUpdate(m, term.WindowSizeMsg{Width: 100, Height: 40})
	require.Equal(t, at, m.st.Anchor, "a late page cannot move the hidden selection")
}

func TestPageDragLeavesUpperEdge(t *testing.T) {
	for _, mode := range []string{"inside", "opposite edge", "keyboard", "wheel", "held", "return to edge"} {
		t.Run(mode, func(t *testing.T) {
			m, older := pageWindow(t, 20)
			m.st, _ = state.Reduce(m.st, state.ScrollBy{Lines: 1 << 20})
			m.View()
			limit := m.cache.MaxScroll()
			m.st, _ = state.Reduce(m.st, state.ScrollToBottom{})
			m.st, _ = state.Reduce(m.st, state.ScrollBy{Lines: limit})
			*m = m.anchor()
			want := 0
			if mode == "keyboard" {
				pageUpdate(m, term.KeyPressMsg{Code: term.KeyPgUp})
				want = m.h / 2
			}
			pageUpdate(m, term.MouseClickMsg{X: 4, Y: 16, Button: term.MouseLeft})
			pageUpdate(m, term.MouseMotionMsg{X: 4, Y: -2, Button: term.MouseLeft})
			pageUpdate(m, edgeMsg{})
			require.Equal(t, 3+want, m.st.PendingScroll)
			y := 8
			switch mode {
			case "held":
				y = 0
				want = 3
			case "wheel":
				pageUpdate(m, term.MouseWheelMsg{X: 4, Y: 0, Button: term.MouseWheelUp})
				want = wheelLines
			case "opposite edge":
				y = m.h
			}
			pageUpdate(m, term.MouseMotionMsg{X: 4, Y: y, Button: term.MouseLeft})
			if mode == "return to edge" {
				// No new tick has requested another step yet.
				y = 0
				pageUpdate(m, term.MouseMotionMsg{X: 4, Y: y, Button: term.MouseLeft})
			}
			require.True(t, m.st.Selection.Dragging)
			assert.Equal(t, want, m.st.PendingScroll)
			head, anchor := m.st.Selection.Head, m.st.Selection.Anchor
			pageUpdate(m, older)
			assert.Equal(t, limit+want, m.st.Scroll)
			assert.Equal(t, anchor, m.st.Selection.Anchor)
			if want == 0 {
				assert.Equal(t, head, m.st.Selection.Head)
			}
			at, _, ok := m.cache.At(4, y, true)
			require.True(t, ok)
			assert.Equal(t, at, m.st.Selection.Head)
		})
	}
}

func TestPageFailureStopsTicking(t *testing.T) {
	m, older := pageWindow(t, 20)
	now := m.st.Now.Add(time.Minute)
	m.deps.Now = func() time.Time { return now }
	older.err = fmt.Errorf("offline")
	pageUpdate(m, older)
	require.True(t, m.ticking)
	assert.True(t, m.pages.retry)
	now = now.Add(time.Second)
	pageUpdate(m, tickMsg(now))
	require.NotNil(t, m.st.Toast, "a slow read should still show the retry hint")
	assert.Contains(t, m.st.Toast.Text, "retry")
	now = now.Add(time.Minute)
	pageUpdate(m, tickMsg(now))
	assert.Empty(t, m.st.Status)
	assert.Nil(t, m.st.Toast)
	assert.False(t, m.ticking)
	assert.Nil(t, m.afterChange())
	assert.Contains(t, m.View().Content, "offline")
}
