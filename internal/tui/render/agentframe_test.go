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
	assert.Regexp(t, `^│ AGENT VIEW · Ada +ctrl\+o back to main · alt\+← alt\+→ switch agents · esc esc interrupts │$`, lines[1], "esc esc while the agent works")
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

// footerAt is the screen's last row, w columns wide, raw and without styles.
func footerAt(s state.State, t render.Theme, w int) (raw, plain string) {
	raw, lines, _ := frameScreen(s, t, w, 30)
	rows := strings.Split(raw, "\n")

	return rows[len(rows)-1], lines[len(lines)-1]
}

// TestFooter_Agents: while subagents run, the compact footer's items on
// the right start with how many, dim, at 80 and 120 columns; the top of
// the screen is as without them.
func TestFooter_Agents(t *testing.T) {
	for _, w := range []int{80, 120} {
		for _, tc := range []struct {
			n    int
			want string
		}{{1, "1 agent · ctrl+t details · / commands"}, {3, "3 agents · ctrl+t details · / commands"}} {
			raw, plain := footerAt(running(tc.n), render.Amber, w)
			assert.True(t, strings.HasSuffix(strings.TrimRight(plain, " "), tc.want), "%d at %d: %q", tc.n, w, plain)
			assert.Equal(t, w, ansi.StringWidth(plain))
			assert.NotContains(t, raw, fg(render.Amber.Accent), "dim")
		}
		_, lines, _ := frameScreen(running(3), render.Amber, w, 30)
		_, without, _ := frameScreen(base(), render.Amber, w, 30)
		assert.Equal(t, without[0], lines[0], "the top as before")
	}
	_, plain := footerAt(base(), render.Amber, 80)
	assert.NotContains(t, plain, "agent", "none while no subagent runs")
	done := apply(base(), engine.AgentUpdated{At: t0, ID: "a1", Nickname: "Ada", State: engine.AgentCompleted, Started: t0})
	_, plain = footerAt(done, render.Amber, 80)
	assert.NotContains(t, plain, "agent")
}

// TestFooter_AgentAsks: a subagent's questions turn the note into `● Rex
// asks you · ctrl+o` in the accent, or how many ask, in both themes; a
// narrow footer cuts its left side first.
func TestFooter_AgentAsks(t *testing.T) {
	ask := func(s state.State, id, agent string, path ...string) state.State {
		return apply(s, session.QuestionsAsked{At: t0, ID: id, CallID: "c" + id, Questions: migration[:1], AgentID: agent, AgentPath: path})
	}
	for _, theme := range []render.Theme{render.Amber, render.AmberLight} {
		for _, w := range []int{80, 120} {
			s := ask(running(3), "q1", "a1", "Ada", "Rex")
			raw, plain := footerAt(s, theme, w)
			assert.Contains(t, plain, "● Rex asks you · ctrl+o", "at %d", w)
			assert.Contains(t, raw, fg(theme.Accent)+"m● Rex asks you · ctrl+o", "in the accent")
			assert.Equal(t, w, ansi.StringWidth(plain))

			_, plain = footerAt(ask(s, "q2", "a2", "Cy"), theme, w)
			assert.Contains(t, plain, "● 2 agents ask you · ctrl+o")
		}
	}
	_, plain := footerAt(ask(running(3), "q1", "a1", "Ada", "Rex"), render.Amber, 40)
	assert.True(t, strings.HasSuffix(strings.TrimRight(plain, " "), "● Rex asks you · ctrl+o"), "%q", plain)
	assert.Equal(t, 40, ansi.StringWidth(plain))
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
