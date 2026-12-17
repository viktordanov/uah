package bubble

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/run/core"
	"github.com/viktordanov/uah-core/run/harness"

	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/internal/tui/state"
	"github.com/viktordanov/uah/internal/tui/term"
	"github.com/viktordanov/uah/testing/harnesstest"
)

const linkText = "See same.go:1"

// Open a real session without submitting a prompt. Keep SessionOpened
// separate from onOpened so a lookup started too early is observable.
func openLinkSession(t *testing.T, m *Model, id, workspace string, recent ...session.LoadedRun) (*session.Session, term.Cmd) {
	t.Helper()
	opts := session.Options{ID: id, Resumed: true, Settings: session.Settings{Workspace: workspace, Provider: "openai-codex", Model: "gpt-6-sol", Effort: "high"}}
	sess, err := session.Open(t.Context(), harnesstest.RunnerEngine(harness.Config{StateDir: t.TempDir()}), opts)
	require.NoError(t, err)
	var opened eventsMsg
	t.Cleanup(func() {
		_ = sess.Close()
		if opened.batches != nil {
			for range opened.batches {
			}
		}
	})
	for i := range recent {
		recent[i].Record.Result.Request.SessionID = id
	}
	next, cmd := m.Update(openedMsg{sess: sess, history: recent})
	*m = next.(Model)
	msg := cmd()
	if batch, ok := msg.(term.BatchMsg); ok {
		for _, c := range batch {
			if ev, ok := c().(eventsMsg); ok {
				opened = ev
			} else {
				t.Error("history dispatched a link lookup before SessionOpened supplied its workspace")
			}
		}
	} else {
		opened = msg.(eventsMsg)
	}
	require.NotNil(t, opened.batches)
	next, cmd = m.Update(opened)
	*m = next.(Model)
	require.Equal(t, id, m.st.SessionID)
	require.Equal(t, workspace, m.st.Settings.Workspace)

	return sess, cmd
}

func previousLinkPage(t *testing.T, m *Model) (string, term.Cmd) {
	t.Helper()
	run := pagedRun("old", 1)
	run.Record.Result.Request.SessionID = m.st.SessionID
	run.Events = append(run.Events, core.AssistantMessage{Text: linkText, Final: true})
	prepared, err := state.PrepareHistory(t.Context(), m.st.Now, "", state.HistoryLoaded{SessionID: m.st.SessionID, Runs: []session.LoadedRun{run}})
	require.NoError(t, err)
	_, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	m.st.OlderRuns = 1
	m.pages.active = &pageRequest{cancel: cancel}
	next, cmd := m.Update(olderMsg{gen: m.gen, request: m.pages.active, prepared: prepared})
	*m = next.(Model)
	require.NotNil(t, cmd)
	for i := range m.st.Items {
		it := &m.st.Items[i]
		if it.Text == linkText {
			require.Contains(t, it.Key, "page1")

			return it.Key, cmd
		}
	}
	t.Fatal("missing older answer")

	return "", nil
}

func linkWorkspace(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "same.go"), []byte("package example\n"), 0o600))

	return root
}

func TestLinkSessionReusedPageKey(t *testing.T) {
	for _, id := range []string{"second", "first"} {
		t.Run(id, func(t *testing.T) {
			m := New(t.Context(), Deps{Mouse: true, FileLinks: state.LinksPeek})
			pageUpdate(&m, term.WindowSizeMsg{Width: 100, Height: 40})
			old, current := linkWorkspace(t), linkWorkspace(t)
			openLinkSession(t, &m, "first", old, pagedRun("latest", 1))
			key, lookup := previousLinkPage(t, &m)
			ready := lookup() // finished but not delivered during the switch
			openLinkSession(t, &m, id, current, pagedRun("latest", 1))
			again, resolve := previousLinkPage(t, &m)
			require.Equal(t, key, again)
			pageUpdate(&m, resolve())
			got := func() string { return m.st.Items[m.st.Order(key)].Links["same.go:1"].Path }
			require.Equal(t, filepath.Join(current, "same.go"), got())
			pageUpdate(&m, ready)
			require.Equal(t, filepath.Join(current, "same.go"), got())
			require.Nil(t, lookup(), "a delayed lookup no longer starts for the old workspace")
			_, _, link := shownFileLink(t, &m)
			require.Equal(t, got(), link.Path)
		})
	}
}

func TestLinkSessionWaitsForCurrentWorkspace(t *testing.T) {
	m := New(t.Context(), Deps{FileLinks: state.LinksPeek})
	openLinkSession(t, &m, "old", linkWorkspace(t), pagedRun("one", 1))
	run := pagedRun("recent", 1)
	run.Record.Result.Request.Workspace = linkWorkspace(t) // historical location
	run.Events = append(run.Events, core.AssistantMessage{Text: linkText, Final: true})
	now := linkWorkspace(t)
	sess, results := openLinkSession(t, &m, "new", now, run)
	require.NoError(t, sess.Close()) // let the next event command finish
	if batch, ok := results().(term.BatchMsg); ok {
		for _, cmd := range batch {
			pageUpdate(&m, cmd())
		}
	}
	for i := range m.st.Items {
		if it := &m.st.Items[i]; it.Text == linkText {
			require.Equal(t, filepath.Join(now, "same.go"), it.Links["same.go:1"].Path)

			return
		}
	}
	t.Fatal("no answer")
}

func TestLinkSessionClearAndRebuild(t *testing.T) {
	m, _ := pageWindow(t, 2)
	m.st.FileLinks = state.LinksPeek
	m.st.Settings.Workspace = linkWorkspace(t)
	key, lookup := previousLinkPage(t, m)
	ready := lookup()
	before := m.st.TranscriptGen
	m.st, _ = state.Reduce(m.st, state.Submit{Text: "/clear"})
	require.Greater(t, m.st.TranscriptGen, before)
	m.st, _ = state.Reduce(m.st, state.HistoryLoaded{SessionID: m.st.SessionID, Runs: []session.LoadedRun{pagedRun("latest", 1)}})
	next, resolve := previousLinkPage(t, m)
	require.Equal(t, key, next)
	pageUpdate(m, ready)
	assert.Empty(t, m.st.Items[m.st.Order(key)].Links)
	pageUpdate(m, resolve())
	require.NotEmpty(t, m.st.Items[m.st.Order(key)].Links)
}

func TestLinkSessionPreviousClick(t *testing.T) {
	for _, phase := range []string{"press", "timer", "peek"} {
		t.Run(phase, func(t *testing.T) {
			m := New(t.Context(), Deps{FileLinks: state.LinksPeek, Mouse: true})
			old := linkWorkspace(t)
			openLinkSession(t, &m, "prior", old, pagedRun("one", 1))
			l := state.FileLink{Path: filepath.Join(old, "same.go")}
			var delayed term.Msg
			switch phase {
			case "press", "timer":
				m.st, _ = state.Reduce(m.st, state.MousePress{At: state.TextPos{Key: "msg:one-00"}, Link: &l})
				if phase == "timer" {
					var effects []state.Effect
					m.st, effects = state.Reduce(m.st, state.MouseRelease{})
					delayed = state.LinkTimer{Seq: effects[0].(state.EffLinkTimer).Seq}
				}
			case "peek":
				next, cmd := m.dispatch(state.OpenLink{Link: l})
				m = next.(Model)
				delayed = cmd()
			}
			openLinkSession(t, &m, "new", linkWorkspace(t), pagedRun("two", 1))
			assert.Nil(t, m.st.Selection)
			assert.Nil(t, m.st.Peek)
			assert.False(t, m.st.LinkWaiting())
			if delayed != nil {
				pageUpdate(&m, delayed)
			}
			assert.Nil(t, m.st.Peek)
		})
	}
}

func TestLinkSessionStaleAgentView(t *testing.T) {
	m := New(t.Context(), Deps{FileLinks: state.LinksPeek})
	openLinkSession(t, &m, "prior", linkWorkspace(t), pagedRun("one", 1))
	m.st, _ = state.Reduce(m.st, state.AgentViewOpened{ID: "child", Nickname: "Ada"})
	intent, gen := m.viewIntent, m.gen
	failed := m.watchAgent("missing")()
	openLinkSession(t, &m, "new", linkWorkspace(t), pagedRun("two", 1))
	assert.Nil(t, m.st.View)
	count := len(m.st.Items)
	pageUpdate(&m, failed)
	assert.Len(t, m.st.Items, count, "a prior watch failure stays with its session")
	m.st, _ = state.Reduce(m.st, state.AgentViewOpened{ID: "child", Nickname: "New"})
	current := m.st.View
	for _, reopen := range []bool{false, true} {
		stopped := false
		events := make(chan core.Event)
		close(events)
		w := &session.AgentWatch{ID: "child", Next: events, Stop: func() { stopped = true }}
		pageUpdate(&m, agentOpenedMsg{w: w, gen: gen, intent: intent, reopen: reopen})
		assert.Truef(t, stopped, "stale reopen=%v", reopen)
		assert.Same(t, current, m.st.View)
	}
	pageUpdate(&m, m.watchAgent("missing")())
	assert.Len(t, m.st.Items, count+1, "current failures are visible")
}

func shownFileLink(t *testing.T, m *Model) (int, int, state.FileLink) {
	t.Helper()
	m.View()
	for y := range m.h {
		for x := range m.w {
			if link, ok := m.cache.LinkAt(x, y); ok {
				return x, y, link
			}
		}
	}
	t.Fatal("no rendered link on the deferred page")

	return 0, 0, state.FileLink{}
}

func TestLinkSessionBeforeRedraw(t *testing.T) {
	m := New(t.Context(), Deps{Mouse: true, FileLinks: state.LinksPeek})
	pageUpdate(&m, term.WindowSizeMsg{Width: 100, Height: 40})
	openLinkSession(t, &m, "one", linkWorkspace(t), pagedRun("latest", 1))
	_, lookup := previousLinkPage(t, &m)
	pageUpdate(&m, lookup())
	x, y, _ := shownFileLink(t, &m)
	openLinkSession(t, &m, "two", linkWorkspace(t), pagedRun("latest", 1))
	// The next frame is still pending. No row belongs to the new session yet.
	pageUpdate(&m, term.MouseClickMsg{X: x, Y: y, Button: term.MouseLeft})
	assert.Nil(t, m.st.Selection)
	pageUpdate(&m, term.MouseReleaseMsg{X: x, Y: y, Button: term.MouseLeft})
	assert.False(t, m.st.LinkWaiting())
}

func TestLinkSessionReopenedPreview(t *testing.T) {
	m := New(t.Context(), Deps{FileLinks: state.LinksPeek})
	link := state.FileLink{Path: filepath.Join(linkWorkspace(t), "same.go")}
	open := func() term.Msg {
		next, cmd := m.dispatch(state.OpenLink{Link: link})
		m = next.(Model)

		return cmd()
	}
	first := open()
	pageUpdate(&m, term.KeyPressMsg{Code: term.KeyEscape})
	require.Nil(t, m.st.Peek)
	require.NoError(t, os.WriteFile(link.Path, []byte("package fresh\n"), 0o600))
	pageUpdate(&m, open())
	require.NotEmpty(t, m.st.Peek.Lines)
	require.Contains(t, m.st.Peek.Lines[0], "fresh")
	pageUpdate(&m, first)
	assert.Contains(t, m.st.Peek.Lines[0], "fresh")
}

func TestLinkSessionCanceledBeforeResolution(t *testing.T) {
	m, _ := pageWindow(t, 2)
	m.st.FileLinks = state.LinksPeek
	m.st.Settings.Workspace = linkWorkspace(t)
	ctx, cancel := context.WithCancel(t.Context())
	m.ctx = ctx
	_, lookup := previousLinkPage(t, m)
	cancel()
	require.Nil(t, lookup())
}

func TestLinkSessionEmptyReopen(t *testing.T) {
	m := New(t.Context(), Deps{FileLinks: state.LinksPeek})
	root := linkWorkspace(t)
	openLinkSession(t, &m, "one", root, pagedRun("latest", 1))
	key, lookup := previousLinkPage(t, &m)
	openLinkSession(t, &m, "one", root)
	require.Nil(t, lookup(), "no work for the old transcript")
	_, ok := m.st.Item(key)
	assert.False(t, ok)
}

func TestAgentView_StaleReopenOfSameAgent(t *testing.T) {
	m := New(t.Context(), Deps{})
	m.st, _ = state.Reduce(m.st, state.AgentViewOpened{ID: "child", Nickname: "New"})
	shown := m.st.View
	m.watchGen = 2
	stopped := false
	w := &session.AgentWatch{ID: "child", Stop: func() { stopped = true }}
	pageUpdate(&m, agentOpenedMsg{w: w, watch: 1, reopen: true})
	assert.True(t, stopped)
	assert.Same(t, shown, m.st.View)
}
