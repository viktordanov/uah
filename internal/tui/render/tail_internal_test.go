package render

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah-core/run/core"
	"github.com/viktordanov/uah-core/run/harness"

	"github.com/viktordanov/uah/internal/codereview"
	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/images"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/internal/tui/state"
)

// Estimating a long unseen item records its height. Remove those estimates
// after warming the pinned window. A full walk would recreate them.
func TestPinnedFrameSkipsStableTail(t *testing.T) {
	s := longTranscript(1024)
	var probes []string
	for i := 100; i < 1000; i += 100 {
		key := fmt.Sprintf("msg:m%d", i)
		s.Items[s.Order(key)].Text = strings.Repeat("x", 1300)
		probes = append(probes, key)
	}
	s.OlderRuns = 2
	c := NewCache(Amber)
	s = scrolledTo(s, c, "top")
	for _, key := range probes {
		require.Contains(t, c.heights, key)
		delete(c.heights, key)
	}
	check := func(phase string) {
		t.Helper()
		frame(s, c)
		for _, key := range probes {
			require.NotContains(t, c.heights, key, "revisited an unchanged distant item during %s", phase)
		}
	}
	check("redraw")
	s, _ = state.Reduce(s, core.RunStarted{At: s.Now, RunID: "next"})
	for i := range 80 {
		s, _ = state.Reduce(s, engine.TextDelta{ItemID: "live", Text: "delta"})
		if i%10 == 0 {
			check("streaming")
		}
	}
	for i := range 80 {
		s, _ = state.Reduce(s, core.UserMessage{At: s.Now, ID: fmt.Sprintf("new-%d", i), Text: "appended"})
	}
	check("append")
	s, _ = state.Reduce(s, engine.TextDelta{ItemID: "live", Text: "middle edit"})
	check("edit behind the live end")
	for range 200 {
		s, _ = state.Reduce(s, engine.TextDelta{ItemID: "live", Text: "!"})
	}
	check("coalesced stream burst")
	s, _ = state.Reduce(s, earlierPage(s))
	check("prepend")
}

func earlierPage(s state.State) state.HistoryPrepended {
	return state.HistoryPrepended{Remaining: 1, Runs: []session.LoadedRun{{
		Record: harness.RunRecord{Complete: true, Result: core.Result{Request: core.Request{RunID: "prior-run", SessionID: s.SessionID}, Status: core.StatusOK, StartedAt: s.Now}},
		Events: []core.Event{core.UserMessage{ID: "prior", Text: "earlier"}, core.AssistantMessage{Text: "older answer", Final: true}},
	}}}
}

// Compare the running aggregate against a direct scan after every mutation,
// including a displaced live item and a layout change.
func TestPinnedTailMatchesDirectScan(t *testing.T) {
	s := longTranscript(200)
	s.OlderRuns = 2
	c := NewCache(Amber)
	s = scrolledTo(s, c, "top")
	f := Frame{Width: 100, Height: 40, Composer: "λ ", ComposerHeight: 1}
	check := func(phase string) {
		t.Helper()
		Screen(s, c, f)
		i := s.Order(c.bottom.Key)
		require.GreaterOrEqual(t, i, -1)
		require.Greater(t, len(s.Items)-i-1, exactTailItems)
		v := viewport{s: &s, c: c, w: f.Width, drawn: make(map[int][]string)}
		lines := v.lines(i)
		rows := len(lines) - 1 - (c.bottom.Line - firstPosition(c.bottom.Key, lines))
		want := state.TailVersion{Items: 1, AnchorRows: rows}
		if i >= 0 {
			want.AnchorVersion = s.Items[i].ActivityVersion()
		}
		for j := i + 1; j < len(s.Items); j++ {
			it := &s.Items[j]
			h := v.height(j)
			rows += h
			if h > 0 {
				want.Items++
				if it.Kind == state.KindAssistant || it.Kind == state.KindReasoning {
					want.Versions += it.ActivityVersion()
				}
				if it.ShowsCompletion(s.Details) {
					want.Completions++
				}
				want.Output += len(it.Text) + len(it.Diff) + len(it.Result) + len(it.ErrorLine) + len(it.Answers) + len(it.Note)
				if s.Details && it.Kind == state.KindAgent {
					want.Output += len(it.Sub)
				}
				if it.Kind == state.KindAgent && it.Detail == engine.AgentErrored && it.Agent != nil {
					want.Output += len(it.Agent.Message)
				}
				if it.Kind == state.KindShell {
					want.Output += max(it.ShellBytes, len(it.Detail))
				}
				if it.Kind == state.KindReview {
					want.Output += it.Version
				}
				if it.Kind == state.KindTool {
					want.Output += len(it.Name)
				}
				if it.Kind == state.KindTool && it.Tool == state.ToolFailed && it.Detail != genericToolFailure && !it.NoMatches() && len(it.Diff) == 0 {
					want.Output += len(it.Detail)
				}
			}
		}
		require.Equal(t, rows, c.scrolled, phase)
		require.Equal(t, want, c.anchorTail, phase)
		if s.Find == nil {
			s, _ = state.Reduce(s, c.AnchorReport(f.Width, f.Height))
		}
	}
	check("initial")
	other := NewCache(Amber)
	frame(s, other)
	s, _ = state.Reduce(s, session.InputDelivered{ID: "m100"})
	check("distant version change")
	frame(s, other)
	require.Equal(t, c.anchorTail, other.anchorTail, "each renderer sees the edit independently")
	s, _ = state.Reduce(s, core.RunStarted{At: s.Now, RunID: "live"})
	s, _ = state.Reduce(s, engine.TextDelta{ItemID: "draft", Text: "first"})
	check("append")
	for i := range 150 {
		s, _ = state.Reduce(s, core.UserMessage{ID: fmt.Sprintf("late-%d", i), Text: "later"})
	}
	check("grow by several blocks")
	old := c.anchorTail
	s, _ = state.Reduce(s, engine.TextDelta{ItemID: "draft", Text: "!"})
	check("middle edit")
	assert.Equal(t, old.Versions+1, c.anchorTail.Versions)
	assert.Equal(t, old.Output+1, c.anchorTail.Output)
	page := earlierPage(s)
	page.Remaining = 0
	for i := range 220 {
		id := fmt.Sprintf("prefix-%03d", i)
		page.Runs[0].Events = append(page.Runs[0].Events, core.UserMessage{ID: id, Text: id})
	}
	s, _ = state.Reduce(s, page)
	check("prepend above anchor")
	s, _ = state.Reduce(s, engine.TextDelta{ItemID: "draft", Text: strings.Repeat("long\n", 30)})
	check("middle edit after prepend")
	s, effects := state.Reduce(s, state.FindOpen{Query: "prefix-"})
	require.Len(t, effects, 1)
	for {
		step, ok := effects[0].(state.ContinueFind)
		if !ok {
			break
		}
		s, effects = state.Reduce(s, step)
		require.Len(t, effects, 1)
	}
	search := effects[0].(state.EffFindInTranscript)
	s, _ = state.Reduce(s, state.Found{Gen: search.Gen, Keys: state.FindIn(search.Docs, search.Query, nil)})
	check("search in prepended items")
	s, _ = state.Reduce(s, state.FindMove{Delta: -219})
	check("anchor with negative offsets")
	s, _ = state.Reduce(s, session.InputDelivered{ID: "prefix-102"})
	check("edit with a negative offset")
	s, _ = state.Reduce(s, state.FindMove{Delta: 100})
	check("another search match")
	s, _ = state.Reduce(s, state.FindCancel{})
	check("restore pin after search")
	for i := range 100 {
		s, _ = state.Reduce(s, session.InputDelivered{ID: fmt.Sprintf("m%d", i+50)})
	}
	check("more edits than the journal holds")
	f.Width = 67
	check("resize")
	s, _ = state.Reduce(s, state.ToggleDetails{})
	check("details")
	s, _ = state.Reduce(s, engine.StreamReset{})
	check("discarded live item")
}

func TestPinnedTailReplacement(t *testing.T) {
	// A reload can have the same session, row count and keys but different
	// content at version zero. The first transcript measured a long row.
	c := NewCache(Amber)
	before := longTranscript(250)
	before.Items[before.Order("msg:m150")].Text = strings.Repeat("x", 2400)
	before = scrolledTo(before, c, "top")
	frame(before, c)
	require.Contains(t, c.heights, "msg:m150")
	// Compare identical first draws of this pin. Locating the pin itself
	// can measure extra rows, so use a separate cache for that walk.
	after := scrolledTo(longTranscript(250), NewCache(Amber), "top")
	fresh := NewCache(Amber)
	frame(after, fresh)
	frame(after, c)
	require.NotContains(t, c.heights, "msg:m150", "a stale estimate survived the replacement")
	require.Equal(t, fresh.anchorTail, c.anchorTail)
	assert.Equal(t, fresh.scrolled, c.scrolled, "a replaced row must not inherit its old height")
}

// ShellOutput appends to Detail. Once the bounded display fills up,
// another output chunk can change the visible rows without growing it.
func TestPinnedShellActivity(t *testing.T) {
	for _, full := range []bool{false, true} {
		t.Run(fmt.Sprintf("full=%t", full), func(t *testing.T) {
			s := longTranscript(240)
			s, _ = state.Reduce(s, session.ShellStarted{ID: "stream", Command: "build", At: s.Now})
			if full {
				s, _ = state.Reduce(s, session.ShellOutput{ID: "stream", Text: strings.Repeat("x", 16<<10), At: s.Now})
			}
			for i := range 90 {
				s, _ = state.Reduce(s, core.UserMessage{ID: fmt.Sprintf("later-%d", i), Text: "another message"})
			}
			c := NewCache(Amber)
			s = scrolledTo(s, c, "top")
			report := func() {
				frame(s, c)
				s, _ = state.Reduce(s, c.AnchorReport(100, 0))
			}
			report()
			require.False(t, s.NewBelow)
			before := s.Anchor
			s, _ = state.Reduce(s, session.ShellOutput{ID: "stream", Text: "first\nsecond\n", At: s.Now})
			report()
			require.Equal(t, before, s.Anchor)
			require.True(t, s.NewBelow)
		})
	}
}

// Review progress changes in place, even when the oldest step falls
// off the list. Neither the steps nor the findings need rendering here.
func TestPinnedReviewActivity(t *testing.T) {
	s := longTranscript(240)
	s, _ = state.Reduce(s, session.ReviewStarted{ID: "test", Hint: "changes", At: s.Now})
	const key = "review:test"
	// Move the review into a cached interior block.
	for i := range 90 {
		s, _ = state.Reduce(s, core.UserMessage{At: s.Now, ID: fmt.Sprintf("after-%d", i), Text: "later"})
	}
	c := NewCache(Amber)
	s = scrolledTo(s, c, "top")
	report := func() {
		frame(s, c)
		s, _ = state.Reduce(s, c.AnchorReport(100, 0))
	}
	report()
	require.False(t, s.NewBelow)
	pin := s.Anchor
	activity := func(e core.Event) session.ReviewActivity {
		return session.ReviewActivity{ID: "test", At: s.Now, Event: e}
	}
	check := func(e any) {
		t.Helper()
		before := c.anchorTail.Output
		s, _ = state.Reduce(s, e)
		report()
		assert.Equal(t, pin, s.Anchor)
		assert.True(t, s.NewBelow, "missing activity for %T", e)
		assert.Greater(t, c.anchorTail.Output, before)
		assert.NotContains(t, c.entries, key)
		s.NewBelow = false
		report()
		assert.False(t, s.NewBelow, "no new event")
	}
	check(activity(core.ToolCalled{CallID: "first", Name: "Bash", Label: "pwd"}))
	check(activity(core.ToolStarted{CallID: "first", OpID: "first", At: s.Now}))
	check(activity(core.ToolFinished{CallID: "first", OpID: "first", OK: true}))
	check(activity(core.ModelResponded{Usage: core.Tokens{InputTokens: 527}}))
	for i := range 100 {
		s, _ = state.Reduce(s, activity(core.ToolCalled{CallID: fmt.Sprint(i), Name: "Bash", Label: "pwd"}))
	}
	report()
	s.NewBelow = false
	steps := func() int { return len(s.Items[s.Order(key)].Review.Steps) }
	require.Equal(t, 100, steps())
	check(activity(core.ToolCalled{CallID: "extra", Name: "Bash", Label: "pwd"}))
	require.Equal(t, 100, steps())
	check(session.ReviewFinished{ID: "test", At: s.Now, Output: codereview.Output{
		Findings:           []codereview.Finding{{Title: "one", Body: "first issue"}, {Title: "two", Body: "second issue"}},
		OverallExplanation: "two findings",
	}})
}

// Detail alone can add a visible failure row. Trigger the pill without
// formatting that distant tool or treating a successful status as output.
func TestPinnedToolFailureDetail(t *testing.T) {
	for _, tc := range []struct {
		name, cmd, detail string
		ok, want          bool
	}{
		{"detail only", "make all", "unable to load the generated manifest", false, true},
		{"success", "make all", "completed", true, false},
		{"generic failure", "make all", "failed", false, false},
		{"no matches", "rg missing", "exit 1", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := longTranscript(240)
			s, _ = state.Reduce(s, core.RunStarted{RunID: "active", At: s.Now})
			s, _ = state.Reduce(s, core.ToolCalled{CallID: "test", Name: "Bash", Label: tc.cmd, At: s.Now})
			s, _ = state.Reduce(s, core.ToolStarted{CallID: "test", OpID: "op", At: s.Now})
			for i := range 90 {
				s, _ = state.Reduce(s, core.UserMessage{At: s.Now, ID: fmt.Sprintf("extra-%d", i), Text: "another message"})
			}
			c := NewCache(Amber)
			s = scrolledTo(s, c, "top")
			report := func() {
				frame(s, c)
				s, _ = state.Reduce(s, c.AnchorReport(100, 0))
			}
			report()
			pin, before := s.Anchor, c.anchorTail.Output
			require.False(t, s.NewBelow)
			s, _ = state.Reduce(s, core.ToolFinished{CallID: "test", OpID: "op", OK: tc.ok, Detail: tc.detail, At: s.Now})
			report()
			assert.Equal(t, pin, s.Anchor)
			assert.Equal(t, tc.want, s.NewBelow)
			assert.Equal(t, tc.want, c.anchorTail.Output > before)
			assert.NotContains(t, c.entries, "call:test")
			it := s.Items[s.Order("call:test")]
			require.Empty(t, it.ErrorLine)
			assert.Equal(t, tc.want, len(c.styles.toolNotes(it)) > 0)
			s.NewBelow = false
			report()
			assert.False(t, s.NewBelow)
			if tc.want {
				// A shorter stderr line can arrive after the fallback
				// detail. It is still fresh output on this pinned row.
				s, _ = state.Reduce(s, engine.ToolOutput{CallID: "test", Output: "no file"})
				report()
				assert.Equal(t, pin, s.Anchor)
				assert.True(t, s.NewBelow)
			}
		})
	}
}

func TestPinnedMergedSkillsHaveNoCompactHeight(t *testing.T) {
	s := longTranscript(250)
	c := NewCache(Amber)
	s = scrolledTo(s, c, "top")
	s, _ = state.Reduce(s, core.ToolCalled{CallID: "head", Name: "SkillUse", Arguments: `{"name":"first"}`})
	frame(s, c)
	before := c.scrolled
	for i := range 90 {
		s, _ = state.Reduce(s, core.ToolCalled{CallID: fmt.Sprint(i), Name: "SkillUse", Arguments: `{"name":"extra"}`})
	}
	frame(s, c)
	require.Equal(t, "call:head", s.Items[len(s.Items)-1].MergedInto)
	assert.Equal(t, before, c.scrolled)
	v := viewport{s: &s, c: c, w: 100}
	assert.Zero(t, v.estimate(&s.Items[len(s.Items)-1]))
	s.Details = true
	assert.Positive(t, v.estimate(&s.Items[len(s.Items)-1]))
	s.Details = false
	s, _ = state.Reduce(s, core.ToolFinished{CallID: "50", OK: false, Detail: "failed"})
	frame(s, c)
	assert.Equal(t, before, c.scrolled, "the failure count stays on the same row")
}

func TestPinnedAcrossExactTail(t *testing.T) {
	image := images.Join("", []images.Image{{Label: "[Image #1]", Ref: strings.Repeat("a", 64) + ".png", Width: 300, Height: 200}})
	require.Empty(t, images.Display(image))
	for _, tc := range []struct {
		name  string
		event core.Event
		want  bool
	}{
		{"answer", core.AssistantMessage{Text: "new output", Final: true}, true},
		{"tool", core.ToolCalled{CallID: "build", Name: "Bash", Label: "build"}, true},
		{"finish", core.RunFinished{Result: core.Result{Request: core.Request{RunID: "active"}, Status: core.StatusOK}}, true},
		{"empty answer", core.AssistantMessage{Final: true}, true},
		{"image only", core.UserMessage{ID: "photo", Text: image}, true},
		{"empty notice", session.Notice{Level: session.LevelInfo}, true},
		{"new review", session.ReviewStarted{ID: "review", Hint: "changes"}, true},
		{"new running child", engine.AgentUpdated{ID: "child", State: engine.AgentRunning}, false},
		{"debug", session.Notice{Level: state.LevelDebug, Message: "internal"}, false},
		{"reasoning", core.ReasoningSummary{Text: "hidden"}, false},
		{"hidden", core.TurnStarted{Turn: 22}, false},
	} {
		t.Run(tc.name, func(t *testing.T) { checkPinnedThreshold(t, tc.event, tc.want) })
	}
}

func checkPinnedThreshold(t *testing.T, event core.Event, want bool) {
	t.Helper()
	s := longTranscript(32)
	s, _ = state.Reduce(s, core.RunStarted{RunID: "active", At: s.Now})
	s, _ = state.Reduce(s, core.UserMessage{ID: "pin", Text: "anchor"})
	s, _ = state.Reduce(s, session.ShellStarted{ID: "job", Command: "build", At: s.Now})
	s, _ = state.Reduce(s, session.ShellOutput{ID: "job", Text: strings.Repeat("extra line\n", 32), At: s.Now})
	for i := range exactTailItems - 1 {
		s, _ = state.Reduce(s, core.UserMessage{ID: fmt.Sprint(i), Text: "later"})
	}
	c := NewCache(Amber)
	s, _ = state.Reduce(s, state.ScrollBy{Lines: 1})
	s, _ = state.Reduce(s, state.Anchored{At: state.TextPos{Key: "msg:pin", Line: 1}, Scroll: 1, Width: 100})
	report := func() {
		frame(s, c)
		s, _ = state.Reduce(s, c.AnchorReport(100, 0))
	}
	report()
	require.Equal(t, exactTailItems, len(s.Items)-s.Order(s.Anchor.Key)-1)
	s.NewBelow = false
	before, pin := s.Scroll, s.Anchor
	s, _ = state.Reduce(s, event)
	report()
	require.Equal(t, pin, s.Anchor)
	require.Equal(t, exactTailItems+1, len(s.Items)-s.Order(s.Anchor.Key)-1)
	require.Less(t, s.Scroll, before, "live shell must shrink at the estimate threshold")
	t.Logf("%T reduced the distance from %d to %d rows, activity=%v", event, before, s.Scroll, s.NewBelow)
	assert.Equal(t, want, s.NewBelow)
	s.NewBelow = false
	report()
	assert.False(t, s.NewBelow, "redraw is not new activity")
}
