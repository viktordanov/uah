package render

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/contextusage"
	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/gitdiff"
	"github.com/viktordanov/uah/internal/images"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/internal/tui/state"
	"github.com/viktordanov/uah/internal/usershell"
)

func reportPinned(s *state.State, c *Cache) {
	frame(*s, c)
	*s, _ = state.Reduce(*s, c.AnchorReport(100, 0))
}

func TestPinnedRunEndReplacesStream(t *testing.T) {
	for _, at := range []string{"top", "middle"} {
		t.Run(at, func(t *testing.T) {
			s := longTranscript(80)
			s, _ = state.Reduce(s, core.RunStarted{RunID: "active", At: s.Now})
			s, _ = state.Reduce(s, engine.TextDelta{ItemID: "draft", Text: strings.Repeat("draft\n", 48)})
			c := NewCache(Amber)
			s = scrolledTo(s, c, at)
			reportPinned(&s, c)
			before, pin := s.Scroll, s.Anchor
			s.NewBelow = false
			s, _ = state.Reduce(s, core.RunFinished{Result: core.Result{Request: core.Request{RunID: "active"}, Status: core.StatusInterrupted}})
			reportPinned(&s, c)
			require.Less(t, s.Scroll, before)
			if at == "top" {
				require.NotEqual(t, pin, s.Anchor, "the working line freed rows at the top")
			} else {
				require.Equal(t, pin, s.Anchor)
			}
			assert.True(t, s.NewBelow, "the interrupted row replaces a much longer stream")
		})
	}
}

func TestPinnedCompactTransitions(t *testing.T) {
	s := longTranscript(80)
	apply := func(ev any) { s, _ = state.Reduce(s, ev) }
	apply(core.RunStarted{RunID: "active", At: s.Now})
	apply(session.ShellStarted{ID: "build", Command: "build", At: s.Now})
	apply(engine.AgentUpdated{ID: "child", Nickname: "Ada", State: engine.AgentRunning, Started: s.Now})
	c := NewCache(Amber)
	apply(state.ScrollBy{Lines: 1})
	apply(state.Anchored{At: state.TextPos{Key: "msg:m40", Line: 1}, Scroll: 1, Width: 100})
	reportPinned(&s, c)
	pin := s.Anchor
	check := func(ev any, want bool) {
		t.Helper()
		s.NewBelow = false
		apply(ev)
		reportPinned(&s, c)
		require.Equal(t, pin, s.Anchor)
		assert.Equal(t, want, s.NewBelow, "after %T", ev)
	}
	check(engine.AgentActivity{ID: "child", Event: core.ToolCalled{CallID: "read", Name: "Bash"}}, false)
	check(engine.AgentUpdated{ID: "child", State: engine.AgentCompleted, Started: s.Now, At: s.Now}, true)
	check(engine.AgentUpdated{ID: "child", State: engine.AgentShutdown}, false)
	check(engine.AgentActivity{ID: "child", Event: core.ToolCalled{CallID: "late", Name: "Bash"}}, false)
	check(engine.AgentUpdated{ID: "other", Nickname: "Dan", State: engine.AgentPendingInit}, true)
	check(engine.AgentUpdated{ID: "other", State: engine.AgentErrored}, true)
	check(engine.AgentUpdated{ID: "other", State: engine.AgentErrored, Message: "missing backend"}, true)
	check(engine.AgentUpdated{ID: "other", State: engine.AgentShutdown}, false)
	check(session.ShellFinished{ID: "build", Result: usershell.Result{Record: usershell.Record{Command: "build"}}}, true)
	check(session.InputDelivered{ID: "build"}, false)
	check(core.ToolCalled{CallID: "head", Name: "SkillUse", Arguments: `{"name":"first"}`}, true)
	check(core.ToolCalled{CallID: "grouped", Name: "SkillUse", Arguments: `{"name":"second"}`}, true)
	check(core.ToolFinished{CallID: "grouped", OK: false, Detail: "failed"}, true)
	check(core.ToolFinished{CallID: "head", OK: true, Detail: "completed"}, false)
	check(state.ContextShown{OK: true}, false)
	check(state.ToggleDetails{}, false)
	check(core.RunFinished{Result: core.Result{Request: core.Request{RunID: "active"}, Status: core.StatusOK}}, false)
	check(state.ToggleDetails{}, false)
}

func TestPinnedStatusOnlyAndImageReflow(t *testing.T) {
	s := longTranscript(24)
	s, _ = state.Reduce(s, state.GraphicsReported{CellWidth: 10, CellHeight: 20, Base: 77})
	s, _ = state.Reduce(s, core.RunStarted{RunID: "active", At: s.Now})
	s, _ = state.Reduce(s, core.UserMessage{ID: "pin", Text: "anchor"})
	ref := strings.Repeat("a", 64) + ".png"
	raw := images.Join("", []images.Image{{Label: "[Image #1]", Ref: ref, Width: 300, Height: 200}})
	s, _ = state.Reduce(s, core.UserMessage{ID: "photo", Text: raw})
	s, _ = state.Reduce(s, core.ToolCalled{CallID: "test", Name: "Bash", Label: "pwd"})
	c := NewCache(Amber)
	s, _ = state.Reduce(s, state.ScrollBy{Lines: 1})
	s, _ = state.Reduce(s, state.Anchored{At: state.TextPos{Key: "msg:pin", Line: 1}, Scroll: 1, Width: 100})
	reportPinned(&s, c)
	s.NewBelow = false
	before := s.Scroll
	s, _ = state.Reduce(s, state.ImageShown{Ref: ref, ID: 77, Cols: 3, Rows: 2})
	s, _ = state.Reduce(s, core.ToolFinished{CallID: "test", OK: true})
	reportPinned(&s, c)
	require.Greater(t, s.Scroll, before)
	assert.False(t, s.NewBelow, "a status update cannot turn an image redraw into output")
}

func TestPinnedTopChildCompletion(t *testing.T) {
	s := longTranscript(80)
	s, _ = state.Reduce(s, core.RunStarted{RunID: "active", At: s.Now})
	s, _ = state.Reduce(s, session.ShellStarted{ID: "build", Command: "build", At: s.Now})
	s, _ = state.Reduce(s, engine.AgentUpdated{ID: "child", Nickname: "Ada", State: engine.AgentRunning, Started: s.Now})
	c := NewCache(Amber)
	s = scrolledTo(s, c, "top")
	reportPinned(&s, c)
	s.NewBelow = false
	pin := s.Anchor
	s, _ = state.Reduce(s, engine.AgentUpdated{ID: "child", State: engine.AgentCompleted, Started: s.Now, At: s.Now})
	reportPinned(&s, c)
	require.Greater(t, s.Order(s.Anchor.Key), s.Order(pin.Key), "the active-child panel freed rows")
	assert.True(t, s.NewBelow, "the child completion still lies below the expanded window")
}

// A viewed agent has its own progress panels and pinned window. The
// previous main frame's clamped distance must not leak into its report.
func TestPinnedTopAgentViewCompletion(t *testing.T) {
	s := longTranscript(4)
	c := NewCache(Amber)
	frame(s, c)
	require.Zero(t, c.PastTop())

	s, _ = state.Reduce(s, state.AgentViewOpened{ID: "child", Nickname: "Ada"})
	*s.View.St = longTranscript(80)
	s, _ = state.Reduce(s, state.AgentEvents{ID: "child", Events: []core.Event{
		core.RunStarted{RunID: "active", At: s.Now},
		engine.AgentUpdated{ID: "nested", Nickname: "Dan", State: engine.AgentRunning, Started: s.Now},
	}})
	s = scrolledTo(s, c, "top")
	reportPinned(&s, c)
	st := s.View.St
	st.NewBelow = false
	pin := st.Anchor
	s, _ = state.Reduce(s, state.AgentEvents{ID: "child", Events: []core.Event{
		engine.AgentUpdated{ID: "nested", State: engine.AgentCompleted, Started: s.Now, At: s.Now},
	}})
	reportPinned(&s, c)
	require.Positive(t, c.view.pastTop, "the nested progress panel freed rows")
	assert.Equal(t, c.view.pastTop, c.AnchorReport(100, 40).PastTop)
	assert.NotEqual(t, pin, st.Anchor)
	assert.True(t, st.NewBelow)
	assert.False(t, s.NewBelow)
	assert.Contains(t, frame(s, c), "New activity")
}

func TestTailVisibilityMatchesRendering(t *testing.T) {
	items := []state.Item{
		{Kind: state.KindRun}, {Kind: state.KindTurn}, {Kind: state.KindFinish},
		{Kind: state.KindUser}, {Kind: state.KindAssistant, Final: true}, {Kind: state.KindReasoning},
		{Kind: state.KindNotice, Level: state.LevelDebug}, {Kind: state.KindNotice},
		{Kind: state.KindContext}, {Kind: state.KindContext, Context: &contextusage.Usage{}},
		{Kind: state.KindContext, Context: &contextusage.Usage{Window: 8000}},
		{Kind: state.KindReview}, {Kind: state.KindReview, Review: &state.Review{Running: true}},
		{Kind: state.KindMCP}, {Kind: state.KindDiff, GitDiff: &gitdiff.Diff{}},
		{Kind: state.KindShell, Tool: state.ToolRunning}, {Kind: state.KindShell, Tool: state.ToolStopped},
		{Kind: state.KindAgent, Detail: engine.AgentRunning}, {Kind: state.KindAgent, Detail: engine.AgentCompleted},
		{Kind: state.KindTool, Name: "SkillUse", MergedInto: "group"}, {Kind: state.KindTool, Name: "Bash", Tool: state.ToolOK},
	}
	c := NewCache(Amber)
	for _, details := range []bool{false, true} {
		for _, reasoning := range []bool{false, true} {
			s := state.State{Details: details, ShowReasoning: reasoning}
			v := viewport{s: &s, c: c, w: 100}
			for i := range items {
				it := &items[i]
				lines := c.styles.itemLines(*it, 100, s.Now, view{details: details, reasoning: reasoning})
				assert.Equal(t, len(lines) > 0, v.estimate(it) > 0, "item %d in details=%v reasoning=%v", i, details, reasoning)
				for _, height := range []int{0, 100} {
					var sum tailSum
					sum.include(&s, it, height) // even a bad measurement cannot change visibility
					assert.Equal(t, len(lines) > 0, sum.items > 0, "item %d in details=%v reasoning=%v height=%d", i, details, reasoning, height)
				}
			}
		}
	}
}

func TestPinnedReflowAndPrependAreSilent(t *testing.T) {
	s := longTranscript(80)
	s.OlderRuns = 2
	s, _ = state.Reduce(s, core.ReasoningSummary{Text: "hidden until toggled"})
	c := NewCache(Amber)
	f := Frame{Width: 100, Height: 40, Composer: strings.Repeat("x\n", 12) + "λ ", ComposerHeight: 13}
	s, _ = state.Reduce(s, state.ScrollBy{Lines: 1 << 30})
	draw := func() {
		t.Helper()
		Screen(s, c, f)
		s, _ = state.Reduce(s, c.AnchorReport(f.Width, f.Height))
		require.False(t, s.NewBelow)
	}
	draw()
	pin := s.Anchor
	f.Composer, f.ComposerHeight = "λ ", 1
	draw()
	require.Greater(t, s.Order(s.Anchor.Key), s.Order(pin.Key), "the window should expand across items")
	s, _ = state.Reduce(s, earlierPage(s))
	require.Equal(t, 1, s.OlderRuns)
	draw()
	f.Width = 70
	draw()
	s, _ = state.Reduce(s, state.ToggleDetails{})
	draw()
	s.ShowReasoning = true
	draw()
}

func TestPinnedCommandAtAnchor(t *testing.T) {
	s := longTranscript(40)
	s, _ = state.Reduce(s, session.ShellStarted{ID: "job", Command: "build", At: s.Now})
	s, _ = state.Reduce(s, core.UserMessage{ID: "later", Text: "later"})
	c := NewCache(Amber)
	s, _ = state.Reduce(s, state.ScrollBy{Lines: 1})
	s, _ = state.Reduce(s, state.Anchored{At: state.TextPos{Key: "msg:job", Line: 2}, Scroll: 1, Width: 100})
	reportPinned(&s, c)
	s.NewBelow = false
	pin, before := s.Anchor, s.Scroll
	s, _ = state.Reduce(s, session.ShellFinished{ID: "job", Result: usershell.Result{Record: usershell.Record{Command: "build"}}})
	reportPinned(&s, c)
	require.Equal(t, pin, s.Anchor)
	require.Greater(t, s.Scroll, before, "the completed command adds a row below its heading")
	assert.True(t, s.NewBelow)
}
