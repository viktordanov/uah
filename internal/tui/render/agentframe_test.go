package render_test

import (
	"fmt"
	"image/color"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah-core/run/core"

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

// TestScreen_AgentsLine: while subagents work, the main view starts with
// a breadcrumb between blank rows, `main  ›` and each agent and how long
// it has run, as many as fit and then how many more, at 80 and 120
// columns; main, the marks, and the times dim, the names not.
func TestScreen_AgentsLine(t *testing.T) {
	const alt = "alt+← alt+→ agents"
	for _, tc := range []struct {
		n, w        int
		want, hints string
	}{
		{1, 80, "  main  ›  Ada 1m 12s", alt},
		{3, 80, "  main  ›  Ada 3m 12s  ·  Rex 2m 12s  ·  Cy 1m 12s", alt},
		{9, 80, "  main  ›  Ada 9m 12s  ·  Rex 8m 12s  ·  Cy 7m 12s  ·  Dot 6m 12s  ·  +5", ""},
		{1, 120, "  main  ›  Ada 1m 12s", alt},
		{3, 120, "  main  ›  Ada 3m 12s  ·  Rex 2m 12s  ·  Cy 1m 12s", alt},
		{9, 120, "  main  ›  Ada 9m 12s  ·  Rex 8m 12s  ·  Cy 7m 12s  ·  Dot 6m 12s  ·  Eve 5m 12s  ·  Fay 4m 12s  ·  Gus 3m 12s  ·  +2", ""},
	} {
		raw, lines, _ := frameScreen(running(tc.n), render.Amber, tc.w, 40)
		got := strings.TrimRight(lines[1], " ")
		if tc.hints == "" {
			assert.Equal(t, tc.want, got, "%d at %d: the hint gives way before an agent", tc.n, tc.w)
		} else {
			assert.Regexp(t, "^"+regexp.QuoteMeta(tc.want)+" +"+regexp.QuoteMeta(tc.hints)+"$", got, "%d at %d", tc.n, tc.w)
			assert.Equal(t, tc.w, ansi.StringWidth(lines[1]), "two columns in from the right end")
		}
		assert.Empty(t, strings.TrimSpace(lines[0]), "a blank row above")
		assert.Empty(t, strings.TrimSpace(lines[2]), "and below")
		assert.LessOrEqual(t, ansi.StringWidth(lines[1]), tc.w)
		row := strings.Split(raw, "\n")[1]
		assert.Contains(t, row, fg(render.Amber.Dim)+"mmain  ›  ")
		assert.Contains(t, row, "mAda"+"\x1b[38;2;", "the name in the terminal's color, its time dim")
		assert.NotContains(t, row, fg(render.Amber.Accent), "no accent")
		assert.NotContains(t, row, "48;2;", "no background")
		golden(t, fmt.Sprintf("agentsline-%d-%d", tc.n, tc.w), trimmed(lines))
	}
}

// TestScreen_AgentsLineNone: no breadcrumb and no blank rows while no
// subagent works, so the main view is as without agents.
func TestScreen_AgentsLineNone(t *testing.T) {
	done := apply(base(), engine.AgentUpdated{At: t0, ID: "a1", Nickname: "Ada", State: engine.AgentCompleted, Started: t0})
	_, lines, _ := frameScreen(done, render.Amber, 80, 24)
	assert.NotContains(t, strings.Join(lines, "\n"), "main  ›", "a finished agent drops off")
	golden(t, "agentsline-none", trimmed(lines))
}

// TestScreen_AgentsLineAsks: an agent whose questions wait reads `Rex asks
// you`, ` asks you` in the accent, with ctrl+o dim two columns in from the
// right end, in both themes; not while an approval takes the keys.
func TestScreen_AgentsLineAsks(t *testing.T) {
	for _, theme := range []struct {
		name string
		t    render.Theme
	}{{"dark", render.Amber}, {"light", render.AmberLight}} {
		for _, w := range []int{80, 120} {
			s := apply(running(3), session.QuestionsAsked{At: t0, ID: "q1", CallID: "c1", Questions: migration[:1], AgentID: "a2", AgentPath: []string{"Rex"}})
			raw, lines, _ := frameScreen(s, theme.t, w, 40)
			// The questions take alt+← and alt+→, so their hint goes.
			assert.Regexp(t, `^  main  ›  Ada 3m 12s  ·  Rex asks you  ·  Cy 1m 12s +ctrl\+o  $`, lines[1])
			assert.Equal(t, w, ansi.StringWidth(lines[1]))
			row := strings.Split(raw, "\n")[1]
			assert.Contains(t, row, "mRex\x1b[38;2;", "the name in the terminal's color")
			assert.Contains(t, row, fg(theme.t.Accent)+"m asks you", "asks you in the accent")
			assert.Contains(t, row, fg(theme.t.Dim)+"mctrl+o")
			golden(t, fmt.Sprintf("agentsline-asks-%s-%d", theme.name, w), trimmed(lines))
			s = apply(s, session.ApprovalRequested{At: t0, ID: "p1", Command: "rm -rf build"})
			_, lines, _ = frameScreen(s, theme.t, w, 40)
			assert.NotContains(t, lines[1], "ctrl+o", "the approval takes the keys")
		}
	}
}

// TestScreen_AgentsLineNickname: a resumed agent that got another
// nickname shows the one it has now, as its program status does.
func TestScreen_AgentsLineNickname(t *testing.T) {
	s := apply(running(1), engine.AgentUpdated{At: t0, ID: "a1", Nickname: "Bea", State: engine.AgentRunning, Started: t0})
	_, lines, _ := frameScreen(s, render.Amber, 80, 24)
	assert.True(t, strings.HasPrefix(lines[1], "  main  ›  Bea "), "%q", lines[1])
	assert.NotContains(t, lines[1], "Ada")
}

// TestScreen_AgentsLineAltHint: the alt hint shows only while alt+← and
// alt+→ would switch agents: not with a draft, where they move by a word,
// nor while an approval or a question takes the keys.
func TestScreen_AgentsLineAltHint(t *testing.T) {
	const alt = "alt+← alt+→ agents"
	draw := func(s state.State, draft string) string {
		out, _ := render.Screen(s, render.NewCache(render.Amber), render.Frame{Width: 120, Height: 40, Composer: "λ " + draft, ComposerHeight: 1, Draft: draft})

		return strings.Split(ansi.Strip(out), "\n")[1]
	}
	assert.Contains(t, draw(running(1), ""), alt)
	assert.NotContains(t, draw(running(1), "fix the"), alt, "with a draft they move by a word")
	asked := apply(running(1), session.QuestionsAsked{At: t0, ID: "q1", CallID: "c1", Questions: migration[:1]})
	assert.NotContains(t, draw(asked, ""), alt, "the questions take the keys")
	approval := apply(running(1), session.ApprovalRequested{At: t0, ID: "p1", Command: "rm -rf build"})
	assert.NotContains(t, draw(approval, ""), alt, "the approval takes the keys")
}

// TestScreen_AgentsLineShort: on a screen too low for the breadcrumb and
// the composer, the breadcrumb's blank rows go first, then the breadcrumb;
// the composer shows whenever it fits, and its row is given only while its
// first line shows.
func TestScreen_AgentsLineShort(t *testing.T) {
	const need = 4 // the composer's two lines, its band row under them, and the footer
	for _, details := range []bool{false, true} {
		s := running(1)
		s.Details = details
		head := 0
		if details {
			head = 1
		}
		for h := 1; h <= head+need+5; h++ {
			out, row := render.Screen(s, render.NewCache(render.Amber), render.Frame{Width: 80, Height: h, Composer: "λ first\n  second", ComposerHeight: 2})
			lines := strings.Split(ansi.Strip(out), "\n")
			require.Len(t, lines, h, "details %v at %d rows", details, h)
			if h >= need {
				require.GreaterOrEqual(t, row, 0, "details %v at %d rows: the composer shows", details, h)
			}
			if row >= 0 {
				assert.Contains(t, lines[row], "λ first", "details %v at %d rows", details, h)
			}
			crumb := rowWith(lines, "main  ›")
			switch {
			case h >= head+3+need:
				assert.Equal(t, head+1, crumb, "details %v at %d rows: the breadcrumb between its blank rows", details, h)
			case h >= head+1+need:
				assert.Equal(t, head, crumb, "details %v at %d rows: the blank rows go first", details, h)
			default:
				assert.Equal(t, -1, crumb, "details %v at %d rows: then the breadcrumb", details, h)
			}
		}
	}
}

// TestScreen_AgentsLineUnderAnApproval: the breadcrumb gives way before an
// approval's panel does, so at any height where the command shows with no
// agent working, it shows with one too, keys and all.
func TestScreen_AgentsLineUnderAnApproval(t *testing.T) {
	approval := session.ApprovalRequested{At: t0, ID: "p1", Command: "rm -rf build", Justification: "clean the build"}
	alone, working := apply(base(), approval), apply(running(1), approval)
	for h := 1; h <= 30; h++ {
		draw := func(s state.State) string {
			out, _ := render.Screen(s, render.NewCache(render.Amber), render.Frame{Width: 80, Height: h, Composer: "λ ", ComposerHeight: 1})

			return ansi.Strip(out)
		}
		before, after := draw(alone), draw(working)
		for _, text := range []string{"rm -rf build", "clean the build"} {
			if strings.Contains(before, text) {
				assert.Contains(t, after, text, "at %d rows", h)
			}
		}
		if strings.Contains(after, "main  ›") {
			assert.Contains(t, after, "rm -rf build", "at %d rows: the breadcrumb only over the whole panel", h)
		}
	}
}

// TestAt_UnderTheAgentsLine: the breadcrumb and its blank rows are not text
// to select: they map to nothing, and the transcript's rows under them map
// to the same lines.
func TestAt_UnderTheAgentsLine(t *testing.T) {
	s, msg, _ := selectRun(t)
	c := render.NewCache(render.Amber)
	tall := func(s state.State) []string {
		out, _ := render.Screen(s, c, render.Frame{Width: 100, Height: 40, Composer: "λ ", ComposerHeight: 1})

		return strings.Split(ansi.Strip(out), "\n")
	}
	before, _, ok := c.At(5, rowWith(tall(s), "show me"), false)
	require.True(t, ok)
	assert.Equal(t, pos(msg, 2, 5), before)

	s = apply(s, engine.AgentUpdated{At: t0, ID: "a1", Nickname: "Ada", State: engine.AgentRunning, Started: t0})
	out := tall(s)
	require.True(t, strings.HasPrefix(out[1], "  main  ›  Ada 0s"), "%q", out[:3])
	for y := range 3 {
		_, _, ok = c.At(3, y, false)
		assert.False(t, ok, "row %d", y)
	}
	got, _, ok := c.At(5, rowWith(out, "show me"), false)
	require.True(t, ok)
	assert.Equal(t, before, got)
}

func rowWith(lines []string, text string) int {
	for i, l := range lines {
		if strings.Contains(l, text) {
			return i
		}
	}

	return -1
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
