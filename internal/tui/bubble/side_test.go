package bubble_test

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/history"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/internal/tui/bubble"
	"github.com/viktordanov/uah/internal/tui/term"
	"github.com/viktordanov/uah/testing/fakellm"
	"github.com/viktordanov/uah/testing/harnesstest"
)

func TestTUI_SideConversationDuringRun(t *testing.T) {
	gate := make(chan struct{})
	server := fakellm.New(t,
		fakellm.Reply{Text: "main done", Deltas: []string{"main streaming"}, Hold: gate},
		fakellm.Reply{Text: "btw-only-orange"},
		fakellm.Reply{Text: "btw-only-lemon"},
		fakellm.Reply{Text: "btw-only-new"},
		fakellm.Reply{Text: "continued main"},
	)
	release := sync.OnceFunc(func() { close(gate) })
	t.Cleanup(release)
	env := harnesstest.NewEnv(t)
	deps := liveDepsIn(t, server, env)
	file, err := history.New(env.StateDir, "", nil)
	require.NoError(t, err)
	deps.History = &file
	d := start(t, deps)
	d.until("session open", func() bool { return d.m.(bubble.Model).Exit().SessionID != "" })
	id := d.m.(bubble.Model).Exit().SessionID
	send := func(text string) {
		d.typeText(text)
		d.key(term.KeyEnter, 0)
	}
	send("first main")
	d.waitFor("main streaming")
	send("/btw btw-only-question")
	d.waitFor("btw-only-orange")
	assert.Contains(t, d.view(), "Main working")
	req := server.Requests()
	require.Len(t, req, 2)
	assert.Equal(t, []string{"first main", "btw-only-question"}, req[1].UserTexts)
	assert.Empty(t, req[1].Tools)
	assert.Empty(t, req[1].CacheKey)
	assert.NotContains(t, req[1].System, env.Workspace)
	assert.Equal(t, req[0].Model, req[1].Model)

	release()
	d.waitIdle()
	d.waitFor("Main idle")
	d.send(term.PasteMsg{Content: "btw-only-next"})
	d.key(term.KeyEnter, term.ModCtrl)
	d.waitFor("btw-only-lemon")
	req = server.Requests()
	require.Len(t, req, 3)
	input, err := json.Marshal(req[2].Input)
	require.NoError(t, err)
	assert.Contains(t, string(input), "btw-only-orange")
	assert.NotContains(t, string(input), "main streaming", "no unfinished reply")
	assert.NotContains(t, string(input), "main done", "the excerpt stays frozen")
	assert.Equal(t, []string{"first main", "btw-only-question", "btw-only-next"}, req[2].UserTexts)

	send("/fork")
	d.waitFor("Commands and forks are unavailable")
	d.key('n', term.ModCtrl)
	d.key('t', term.ModCtrl)
	d.key('r', term.ModCtrl)
	assert.Contains(t, d.view(), "By the way")
	d.key(term.KeyEscape, 0)
	assert.NotContains(t, d.view(), "btw-only-")
	assert.Contains(t, d.view(), "main done")
	assert.Equal(t, id, d.m.(bubble.Model).Exit().SessionID)
	assert.Empty(t, d.draft())
	d.key(term.KeyUp, 0)
	assert.Equal(t, "first main", d.draft())
	d.key(term.KeyDown, 0)
	send("/btw")
	d.waitFor("By the way")
	assert.NotContains(t, d.view(), "btw-only-")
	send("btw-only-fresh")
	d.waitFor("btw-only-new")
	req = server.Requests()
	require.Len(t, req, 4)
	input, err = json.Marshal(req[3].Input)
	require.NoError(t, err)
	assert.Contains(t, string(input), "main done")
	assert.NotContains(t, string(input), "btw-only-orange")
	assert.NotContains(t, string(input), "btw-only-question")
	d.key('c', term.ModCtrl)
	send("second main")
	d.waitFor("continued main")
	d.waitIdle()
	req = server.Requests()
	require.Len(t, req, 5)
	input, err = json.Marshal(req[4].Input)
	require.NoError(t, err)
	assert.NotContains(t, string(input), "btw-only-")
	d.key('t', term.ModCtrl)
	assert.NotContains(t, d.view(), "btw-only-")
	send("/quit")
	d.waitQuit()
	runs, err := session.Load(env.StateDir, id)
	require.NoError(t, err)
	assert.Len(t, runs, 2)
	entries, err := file.Load()
	require.NoError(t, err)
	assert.Len(t, entries, 2)
	require.NoError(t, filepath.WalkDir(env.StateDir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || !entry.Type().IsRegular() {
			return err
		}
		b, err := os.ReadFile(path)
		assert.NotContains(t, string(b), "btw-only-", path)
		return err
	}))
}

func TestTUI_SideCancelAndInput(t *testing.T) {
	gate := make(chan struct{})
	server := fakellm.New(t, fakellm.Reply{Text: "stale answer", Gate: gate}, fakellm.Reply{Text: "fresh answer"})
	t.Cleanup(func() { close(gate) })
	d := start(t, liveDeps(t, server))
	d.until("session open", func() bool { return d.m.(bubble.Model).Exit().SessionID != "" })
	d.typeText("/btw forgotten")
	d.key('w', term.ModCtrl)
	d.key('c', term.ModCtrl)
	d.key('y', term.ModCtrl)
	assert.Empty(t, d.draft())
	assert.Zero(t, d.m.(bubble.Model).Prompts())
	d.typeText("/btw hold")
	d.key(term.KeyEnter, 0)
	d.until("side request", func() bool { return len(server.Requests()) == 1 })
	d.key(term.KeyEscape, 0)
	assert.False(t, d.m.(bubble.Model).Exit().Resumable)
	d.typeText("/btw")
	d.key(term.KeyEnter, 0)
	d.waitFor("By the way")
	d.send(term.PasteMsg{Content: strings.Repeat("x", engine.SideQuestionBytes+1)})
	d.waitFor("Paste too long")
	d.typeText("fresh")
	d.key(term.KeyEnter, 0)
	if strings.Contains(d.view(), "Closing previous") {
		d.until("cancellation", func() bool {
			d.key(term.KeyEnter, 0)
			return strings.Contains(d.view(), "Thinking")
		})
	}
	d.waitFor("fresh answer")
	assert.NotContains(t, d.view(), "stale answer")
	assert.Equal(t, []string{"fresh"}, server.Requests()[1].UserTexts)
	d.key(term.KeyEscape, 0)
	assert.Zero(t, d.m.(bubble.Model).Prompts())
	assert.False(t, d.m.(bubble.Model).Exit().Resumable)
	d.typeText("/quit")
	d.key(term.KeyEnter, 0)
	d.waitQuit()
}

func TestTUI_SideStartAndResize(t *testing.T) {
	server := fakellm.New(t, fakellm.Reply{Text: strings.Repeat("wide 🧪 text\n", 30) + "last reply"})
	deps := liveDeps(t, server)
	deps.Prompt = "/btw startup"
	d := start(t, deps)
	d.waitFor("last reply")
	d.send(term.PasteMsg{Content: "question\nanother line"})
	for _, size := range [][2]int{{50, 10}, {20, 6}, {16, 5}, {8, 4}, {100, 30}} {
		w, h := size[0], size[1]
		d.send(term.WindowSizeMsg{Width: w, Height: h})
		v := d.m.View()
		if w >= 16 && h >= 5 {
			require.NotNil(t, v.Cursor)
			assert.GreaterOrEqual(t, v.Cursor.X, 0)
			assert.GreaterOrEqual(t, v.Cursor.Y, 0)
			assert.Less(t, v.Cursor.X, w)
			assert.Less(t, v.Cursor.Y, h)
		} else {
			assert.Nil(t, v.Cursor)
		}
		rows := strings.Split(v.Content, "\n")
		require.LessOrEqual(t, len(rows), h)
		for _, row := range rows {
			assert.LessOrEqual(t, ansi.StringWidth(row), w, ansi.Strip(row))
		}
	}
	assert.Contains(t, d.view(), "last reply")
	d.key(term.KeyPgUp, 0)
	assert.NotContains(t, d.view(), "last reply")
	d.key(term.KeyPgDown, 0)
	assert.Contains(t, d.view(), "last reply")
	d.key(term.KeyEscape, 0)
	assert.Empty(t, d.draft())
	assert.False(t, d.m.(bubble.Model).Exit().Resumable)
	d.typeText("/quit")
	d.key(term.KeyEnter, 0)
	d.waitQuit()
}

func TestTUI_MainQuestionsCannotTakeSideText(t *testing.T) {
	deps, llm := questionDeps(t)
	d := start(t, deps)
	d.until("session open", func() bool { return d.m.(bubble.Model).Exit().SessionID != "" })
	d.typeText("plan")
	d.key(term.KeyEnter, 0)
	// No command results have reached Update since sending the main prompt.
	d.typeText("/btw unsubmitted")
	d.waitFor("Which way should the migration take?")
	assert.Empty(t, d.draft())
	d.key(term.KeyEscape, 0)
	d.until("the original side draft", func() bool { return d.draft() == "/btw unsubmitted" })
	d.key('c', term.ModCtrl)
	d.typeText("/quit")
	d.key(term.KeyEnter, 0)
	d.waitQuit()
	for _, req := range llm.Requests() {
		input, err := json.Marshal(req.Input)
		require.NoError(t, err)
		assert.NotContains(t, string(input), "unsubmitted")
	}
}
