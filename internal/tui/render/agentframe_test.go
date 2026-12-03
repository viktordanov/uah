package render_test

import (
	"fmt"
	"image/color"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uagent/core"

	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/internal/tui/render"
	"github.com/viktordanov/uah/internal/tui/state"
)

// viewing is the session with Ada working and her view open on a run of
// hers that is live: a message, a tool call, and an answer.
func viewing() state.State {
	s := apply(base(), engine.AgentUpdated{At: t0, ID: "a1", Nickname: "Ada", State: engine.AgentRunning, Started: t0})
	s = apply(s, core.AssistantMessage{At: t0, Text: "the parent's answer", Final: true})

	return apply(s, state.AgentViewOpened{ID: "a1", Nickname: "Ada", Events: []core.Event{
		session.SessionOpened{At: t0, ID: "a1", Settings: session.Settings{Provider: "openai", Model: "gpt-6-luna", Effort: "medium", Workspace: "/w"}},
		core.RunStarted{At: t0, RunID: "r1"},
		core.UserMessage{At: t0, ID: "m1", Text: "Review internal/tui/render for width bugs."},
		core.ToolCalled{At: t0, CallID: "c1", Name: "Bash", Label: "go test ./internal/tui/render"},
		core.ToolFinished{At: t0, CallID: "c1", Name: "Bash", OK: true, Detail: "exit 0", Duration: 3 * time.Second},
		core.AssistantMessage{At: t0, Text: "wrap() counted bytes, not cells. Fixed; the tests pass.", Final: true},
	}})
}

// frameScreen draws s at w×h in the theme and returns the raw screen, its
// lines without styles, and the composer's row.
func frameScreen(s state.State, t render.Theme, w, h int) (raw string, lines []string, row int) {
	raw, row = render.Screen(s, render.NewCache(t), render.Frame{Width: w, Height: h, Composer: "λ ", ComposerHeight: 1})

	return raw, strings.Split(ansi.Strip(raw), "\n"), row
}

func trimmed(lines []string) string {
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = strings.TrimRight(l, " ")
	}

	return strings.Join(out, "\n") + "\n"
}

// TestScreen_AgentViewFrame: inside an agent's view the frame runs around
// the whole screen, every row exactly the width, the band under its top
// edge; the composer's row is inside it. Below 40 columns only the band
// shows, and nothing is wider than the screen.
func TestScreen_AgentViewFrame(t *testing.T) {
	s := viewing()
	for _, w := range []int{120, 80, 36} {
		t.Run(fmt.Sprint(w), func(t *testing.T) {
			_, lines, row := frameScreen(s, render.Amber, w, 20)
			require.Len(t, lines, 20)
			for i, l := range lines {
				if w >= 40 {
					assert.Equal(t, w, ansi.StringWidth(l), "row %d fills the frame", i)
				} else {
					assert.LessOrEqual(t, ansi.StringWidth(l), w, "row %d", i)
				}
			}
			require.Positive(t, row)
			assert.Contains(t, lines[row], "λ", "the composer's row")
			golden(t, fmt.Sprintf("agentview-%d", w), trimmed(lines))
		})
	}
	_, lines, _ := frameScreen(s, render.Amber, 120, 20)
	assert.Regexp(t, `^│ AGENT VIEW · Ada +alt\+← alt\+→ switch agents · esc esc interrupts │$`, lines[1], "esc esc while the agent works")
	assert.True(t, strings.HasPrefix(lines[19], "╰"))
	_, lines, _ = frameScreen(s, render.Amber, 36, 20)
	assert.Equal(t, " AGENT VIEW · Ada", strings.TrimRight(lines[0], " "), "the keys go first")
	assert.NotContains(t, strings.Join(lines, "\n"), "│ AGENT", "no frame")
}

// TestScreen_AgentViewThemes: the frame and the band take the theme's
// accent, the band's words the band's color on it, in both themes.
func TestScreen_AgentViewThemes(t *testing.T) {
	for _, theme := range []struct {
		name string
		t    render.Theme
	}{{"dark", render.Amber}, {"light", render.AmberLight}} {
		t.Run(theme.name, func(t *testing.T) {
			raw, lines, _ := frameScreen(viewing(), theme.t, 80, 20)
			first := strings.Split(raw, "\n")[0]
			assert.Contains(t, first, fg(theme.t.Accent), "the frame in the accent")
			band := strings.Split(raw, "\n")[1]
			assert.Contains(t, band, bg(theme.t.Accent), "the band on the accent")
			assert.Contains(t, band, fg(theme.t.Band), "in the band's color")
			golden(t, "agentview-80-"+theme.name, trimmed(lines))
		})
	}
}

// TestScreen_AgentViewAsker: the asking agent's view (ctrl+o) names only
// the key that goes back, and the questions stay inside the frame.
func TestScreen_AgentViewAsker(t *testing.T) {
	s := apply(viewing(), session.QuestionsAsked{At: t0, ID: "q1", CallID: "c1", Questions: migration[:1], AgentID: "a1", AgentPath: []string{"Ada", "Rex"}})
	s = apply(s, state.QuestionAgent{})
	_, lines, _ := frameScreen(s, render.Amber, 100, 40)
	assert.Regexp(t, `^│ AGENT VIEW · Ada +ctrl\+o back to main │$`, lines[1])
	assert.NotContains(t, lines[1], "alt+←", "up is the main agent at the first level")
	out := strings.Join(lines, "\n")
	assert.Contains(t, out, "│╭─ ? Migration · agent Ada › Rex", "the panel inside the frame")
	for i, l := range lines {
		assert.Equal(t, 100, ansi.StringWidth(l), "row %d", i)
	}
}

// TestScreen_AgentViewSmall: a screen too low for the frame shows the
// band alone.
func TestScreen_AgentViewSmall(t *testing.T) {
	_, lines, row := frameScreen(viewing(), render.Amber, 80, 7)
	require.Len(t, lines, 7)
	assert.True(t, strings.HasPrefix(lines[0], " AGENT VIEW · Ada"))
	assert.Contains(t, lines[row], "λ")
}

func bg(c color.Color) string {
	r, g, b, _ := c.RGBA()

	return fmt.Sprintf("48;2;%d;%d;%d", r>>8, g>>8, b>>8)
}

// running are n working subagents, started a minute and more apart.
func running(n int) state.State {
	s := base()
	for i := range n {
		started := t0.Add(-time.Duration(n-i) * time.Minute)
		s = apply(s, engine.AgentUpdated{At: t0, ID: fmt.Sprintf("a%d", i+1), Nickname: names[i], State: engine.AgentRunning, Started: started})
	}

	return apply(s, state.Tick{Now: t0.Add(12 * time.Second)})
}

var names = []string{"Ada", "Rex", "Cy", "Dot", "Eve", "Fay", "Gus", "Hal", "Ivy"}

// TestScreen_AgentStrip: while subagents work, the main view's first row
// is the strip: the count, each agent and its state, as many as fit in 80
// columns and then how many more.
func TestScreen_AgentStrip(t *testing.T) {
	for _, tc := range []struct {
		n    int
		want string
	}{
		{1, "▍ 1 agent  Ada running 1m 12s"},
		{3, "▍ 3 agents  Ada running 3m 12s  Rex running 2m 12s  Cy running 1m 12s"},
		{9, "▍ 9 agents  Ada running 9m 12s  Rex running 8m 12s  Cy running 7m 12s  +6 more"},
	} {
		t.Run(fmt.Sprint(tc.n), func(t *testing.T) {
			_, lines, _ := frameScreen(running(tc.n), render.Amber, 80, 24)
			assert.Equal(t, tc.want, strings.TrimRight(lines[0], " "))
			assert.Equal(t, 80, ansi.StringWidth(lines[0]), "on the band across the width")
		})
	}
	golden(t, "agentstrip-3", screen(running(3), ""))
}

// TestScreen_AgentStripNone: no strip while no subagent works, so the main
// view is drawn as without agents.
func TestScreen_AgentStripNone(t *testing.T) {
	done := apply(base(), engine.AgentUpdated{At: t0, ID: "a1", Nickname: "Ada", State: engine.AgentCompleted, Started: t0})
	for _, s := range []state.State{base(), done} {
		_, lines, _ := frameScreen(s, render.Amber, 80, 24)
		assert.NotContains(t, strings.Join(lines, "\n"), "▍")
		assert.NotContains(t, strings.Join(lines, "\n"), "agents")
	}
}

// TestScreen_AgentStripAsks: an agent whose questions wait shows first,
// `asks you` in the accent, and ctrl+o opens it from the right end; not
// while an approval covers the questions.
func TestScreen_AgentStripAsks(t *testing.T) {
	for _, theme := range []render.Theme{render.Amber, render.AmberLight} {
		s := apply(running(9), session.QuestionsAsked{At: t0, ID: "q1", CallID: "c1", Questions: migration[:1], AgentID: "a5", AgentPath: []string{"Eve", "Rex"}})
		raw, lines, _ := frameScreen(s, theme, 80, 30)
		assert.Regexp(t, `^▍ 9 agents  Eve asks you  Ada running 9m 12s  .*\+\d more +ctrl\+o open $`, lines[0])
		assert.Equal(t, 80, ansi.StringWidth(lines[0]))
		top := strings.Split(raw, "\n")[0]
		assert.Contains(t, top, fg(theme.Accent)+"masks you", "asks you in the accent")
		assert.Contains(t, top, bg(theme.Band), "on the band")
	}
	s := apply(running(1), session.QuestionsAsked{At: t0, ID: "q1", CallID: "c1", Questions: migration[:1], AgentID: "a1", AgentPath: []string{"Ada"}})
	_, lines, _ := frameScreen(s, render.Amber, 80, 30)
	assert.Regexp(t, `^▍ 1 agent  Ada asks you +ctrl\+o open $`, lines[0])
	s = apply(s, session.ApprovalRequested{At: t0, ID: "p1", Command: "rm -rf build"})
	_, lines, _ = frameScreen(s, render.Amber, 80, 30)
	assert.NotContains(t, lines[0], "ctrl+o", "the approval takes the keys")
}

// TestAt_UnderTheStrip: the strip is not text to select: its row maps to
// nothing, and the transcript's rows under it map to the same lines as
// without it.
func TestAt_UnderTheStrip(t *testing.T) {
	s, msg, _ := selectRun(t)
	c := render.NewCache(render.Amber)
	plain := strings.Split(ansi.Strip(rawScreen(s, c)), "\n")
	row := rowWith(plain, "show me")
	before, _, ok := c.At(5, row, false)
	require.True(t, ok)
	assert.Equal(t, pos(msg, 2, 5), before)

	s = apply(s, engine.AgentUpdated{At: t0, ID: "a1", Nickname: "Ada", State: engine.AgentRunning, Started: t0})
	out := strings.Split(ansi.Strip(rawScreen(s, c)), "\n")
	require.True(t, strings.HasPrefix(out[0], "▍ 1 agent"))
	_, _, ok = c.At(3, 0, false)
	assert.False(t, ok, "the strip")
	got, text, ok := c.At(5, rowWith(out, "show me"), false)
	require.True(t, ok)
	assert.Equal(t, before, got)
	assert.NotContains(t, text, "agent")
	got, _, ok = c.At(0, 0, true)
	require.True(t, ok, "a drag onto the strip clamps to the transcript")
	assert.NotEqual(t, "", got.Key)
	assert.Negative(t, c.Edge(0), "and scrolls up from it")
}

func rowWith(lines []string, text string) int {
	for i, l := range lines {
		if strings.Contains(l, text) {
			return i
		}
	}

	return -1
}
