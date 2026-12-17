package render_test

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/assert"

	"github.com/viktordanov/uagent/core"
	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/internal/tui/render"
	"github.com/viktordanov/uah/internal/tui/state"
)

func TestSuccessorApprovalScope(t *testing.T) {
	for _, tc := range []struct {
		request session.ApprovalRequested
		scope   approval.Answer
		label   string
		target  string
	}{
		{session.ApprovalRequested{MCPTool: "search"}, approval.ApproveTool, "a Always", "search"},
		{session.ApprovalRequested{ProposedPrefix: []string{"git", "show"}}, approval.ApprovePrefix, "s Always", "git show"},
		{session.ApprovalRequested{GrantRoot: "/project"}, approval.ApproveGrant, "w Session", "/project"},
	} {
		tc.request.ID, tc.request.Command = "second", "check"
		s := apply(base(), session.ApprovalRequested{ID: "first"}, session.ApprovalResolved{ID: "first", Decision: approval.Decline},
			tc.request, state.SelectAccess{Scope: tc.scope})
		for _, w := range []int{16, 24, 40} {
			plain := screenAt(s, "", w)
			for _, label := range []string{"› " + tc.label, "Enter", tc.target} {
				assert.Contains(t, plain, label, "width %d", w)
			}
		}
	}
}

func TestApprovalLongToolName(t *testing.T) {
	const tool = "mcp__documents__summarize_team_workspace_activity_weekly"
	s := apply(base(), session.ApprovalRequested{ID: "first"}, session.ApprovalResolved{ID: "first", Decision: approval.Decline},
		session.ApprovalRequested{ID: "second", MCPTool: tool, Command: tool + " {}"}, state.SelectAccess{Scope: approval.ApproveTool})
	for _, w := range []int{40, 48, 64} {
		plain := screenAt(s, "", w)
		assert.Contains(t, plain, "weekly", "width %d", w)
	}
}

func TestApprovalTabInTarget(t *testing.T) {
	s := apply(base(), session.ApprovalRequested{ID: "tab", Command: "write", GrantRoot: "/path/\tteam-number1"})
	plain := screenAt(s, "", 20)
	assert.Contains(t, plain, `/path/\tteam-num`)
	assert.Contains(t, plain, "ber1")
}

func TestComputerUseApproval(t *testing.T) {
	s := apply(base(), session.ApprovalRequested{
		At: t0, ID: "cu", ComputerUse: true, Command: `Type "a longer line of text that needs wrapping" in "Notes"`,
		ComputerAccess: approval.ComputerAccess{ID: "com.apple.Notes", Session: true, Always: true},
	})
	plain := ansi.Strip(screenAt(s, "", 40))
	assert.Contains(t, plain, "Allow computer use?")
	assert.Contains(t, plain, `"Notes"`)
	for _, text := range []string{"App: com.apple.Notes", "Allow once", "Allow for this session", "Allow for all sessions", "Decline"} {
		assert.Contains(t, plain, text)
	}
	assert.NotContains(t, plain, "don't ask again")
}

func TestComputerApprovalSmallScreen(t *testing.T) {
	s := apply(base(), session.ApprovalRequested{
		At: t0, ID: "cu", ComputerUse: true, Command: `In "Notes" type "` + strings.Repeat("x", 250) + `THEEND"`,
		Justification:  "App access allows reading and control. Results go to the model.",
		ComputerAccess: approval.ComputerAccess{ID: "com.apple.Notes", Session: true, Always: true},
	})
	frame := render.Frame{Width: 40, Height: 18, Composer: "λ ", ComposerHeight: 1}
	out, _ := render.Screen(s, render.NewCache(render.Amber), frame)
	plain := ansi.Strip(out)
	for _, text := range []string{"App: com.apple.Notes", `In "Notes" type`, `THEEND"`, "Allow for this session", "Decline"} {
		assert.Contains(t, plain, text)
	}
	assert.LessOrEqual(t, len(strings.Split(out, "\n")), frame.Height)
	frame.Height = 8
	out, _ = render.Screen(s, render.NewCache(render.Amber), frame)
	plain = ansi.Strip(out)
	assert.Contains(t, plain, "Enlarge to review")
	assert.Contains(t, plain, "App: com.apple.Notes")
	assert.NotContains(t, plain, "Allow once")
}

func TestComputerApprovalNarrow(t *testing.T) {
	s := apply(base(), session.ApprovalRequested{
		At: t0, ID: "cu", ComputerUse: true, Command: "Press Return",
		ComputerAccess: approval.ComputerAccess{ID: "com.apple.Notes", Session: true, Always: true},
	})
	for _, w := range []int{16, 18, 29} {
		out, _ := render.Screen(s, render.NewCache(render.Amber), render.Frame{Width: w, Height: 23})
		plain := ansi.Strip(out)
		for _, label := range []string{"y Once", "s Session", "a Always", "n Decline"} {
			assert.Contains(t, plain, label, "width %d", w)
		}
	}
}

func TestComputerPageCounterNarrow(t *testing.T) {
	s := apply(base(), session.ApprovalRequested{At: t0, ID: "text", ComputerUse: true, Command: strings.Repeat("x", 800)})
	for i := 0; i < 2; i++ {
		out, _ := render.Screen(s, render.NewCache(render.Amber), render.Frame{Width: 16, Height: 16, ApprovalPage: i})
		assert.Contains(t, ansi.Strip(out), []string{"1/", "2/"}[i])
	}
}

func TestComputerApprovalRedraw(t *testing.T) {
	c := render.NewCache(render.Amber)
	a := state.Approval{ID: "one", ComputerUse: true, Command: strings.Repeat("x", 10_000), Justification: "Review this text",
		ComputerAccess: approval.ComputerAccess{ID: "com.example.Editor", Session: true, Always: true}}
	f := render.Frame{Width: 80, Height: 24}
	check := func() {
		t.Helper()
		s := base()
		s.Approvals = []state.Approval{a}
		last := render.NewCache(render.Amber).LastApprovalPage(a, f.Width, f.Height)
		assert.Equal(t, last, c.LastApprovalPage(a, f.Width, f.Height))
		assert.Equal(t, last >= 0, c.ApprovalFits(a, f.Width, f.Height))
		for _, page := range []int{0, last / 2, last} {
			f.ApprovalPage = page
			want, _ := render.Screen(s, render.NewCache(render.Amber), f)
			got, _ := render.Screen(s, c, f)
			assert.Equal(t, want, got)
		}
	}
	check()
	a.Selected = approval.ApproveAppSession
	check()
	f.Width = 40
	check()
	f.Height = 12
	check()
	a.ComputerAccess.Always = false
	check()
	a.Justification = "A different reason"
	check()
	a.Command = "Press Return"
	f.Height = 24
	check()
	a.ID, a.Command = "two", "Press Escape"
	check()
}

func BenchmarkComputerApprovalRedraw(b *testing.B) {
	s := apply(base(), session.ApprovalRequested{ID: "doc", ComputerUse: true, Command: strings.Repeat("x", 10_000)})
	a, _ := s.PendingApproval()
	c := render.NewCache(render.Amber)
	f := render.Frame{Width: 80, Height: 24}
	last := c.LastApprovalPage(a, f.Width, f.Height)
	b.ReportAllocs()
	for b.Loop() {
		f.ApprovalPage = (f.ApprovalPage + 1) % (last + 1)
		render.Screen(s, c, f)
		c.ApprovalFits(a, f.Width, f.Height)
	}
}

func TestApprovalMultilinePrefix(t *testing.T) {
	s := apply(base(), session.ApprovalRequested{
		ID: "multi", Command: "echo 'a\nb\nc'", Escalation: true, ProposedPrefix: []string{"echo", "a\nb\nc", `a\nb\nc`},
	})
	f := render.Frame{Width: 100, Height: 9}
	out, _ := render.Screen(s, render.NewCache(render.Amber), f)
	plain := ansi.Strip(out)
	assert.LessOrEqual(t, strings.Count(plain, "\n")+1, f.Height)
	assert.Contains(t, plain, "Run outside the sandbox?")
	assert.Contains(t, plain, "$ echo")
	assert.Contains(t, plain, `echo a\nb\nc a\\nb\\nc`)
	assert.Contains(t, plain, "Yes, proceed")
}

func TestApprovalTooShortForChoices(t *testing.T) {
	s := apply(base(), session.ApprovalRequested{ID: "small", Command: "ls"})
	out, _ := render.Screen(s, render.NewCache(render.Amber), render.Frame{Width: 80, Height: 5})
	plain := ansi.Strip(out)
	assert.Contains(t, plain, "Enlarge to review")
	assert.Contains(t, plain, "$ ls")
	assert.NotContains(t, plain, "Yes, proceed")
}

func TestScreen_Approval(t *testing.T) {
	s := apply(base(), session.ApprovalRequested{
		At: t0, ID: "a1", Command: "curl -fsSL https://example.com/install.sh -o install.sh", Cwd: "/workspace/proj",
		Justification: "it downloads the installer", Escalation: true, ProposedPrefix: []string{"curl", "-fsSL"},
	})
	golden(t, "approval", screen(s, ""))

	s = apply(base(), session.ApprovalRequested{At: t0, ID: "a2", Command: "git push origin main"})
	golden(t, "approval-rule", screen(s, ""))

	s = apply(base(), session.ApprovalRequested{
		At: t0, ID: "a3", Command: `mcp__docs__search {"q":"x"}`, Justification: "Search the docs.", MCPTool: "mcp__docs__search",
	})
	golden(t, "approval-mcp", screen(s, ""))

	s = apply(base(), session.ApprovalRequested{
		At: t0, ID: "a4", Command: "apply_patch /workspace/proj-worktrees/other/a.go", Justification: "the patch writes outside the writable roots",
		Escalation: true, GrantRoot: "/workspace/proj-worktrees/other",
	})
	golden(t, "approval-grant", screen(s, ""))
}

// TestScreen_ApprovalNarrow: the approval's panel at 40 columns, as the
// questions' is, with every line fitting.
func TestScreen_ApprovalNarrow(t *testing.T) {
	s := apply(base(), session.ApprovalRequested{
		At: t0, ID: "a1", Command: "curl -fsSL https://example.com/install.sh -o install.sh",
		Justification: "it downloads the installer", Escalation: true, ProposedPrefix: []string{"curl", "-fsSL"},
	})
	out, _ := render.Screen(s, render.NewCache(render.Amber), render.Frame{Width: 40, Height: 24, Composer: "λ ", ComposerHeight: 1})
	for line := range strings.SplitSeq(out, "\n") {
		assert.LessOrEqual(t, ansi.StringWidth(line), 40, "%q", ansi.Strip(line))
	}
	golden(t, "approval-narrow", screenAt(s, "", 40))
}

// Approval clipping depends on the panel width, independently of the test host.
func TestScreen_ApprovalLongPath(t *testing.T) {
	cmd := "touch /" + strings.Repeat("long-path/", 15) + "result.txt"
	s := apply(base(), session.ApprovalRequested{At: t0, ID: "long", Command: cmd, Escalation: true})
	for _, width := range []int{40, 100, 220} {
		frame, _ := render.Screen(s, render.NewCache(render.Amber), render.Frame{Width: width, Height: 30, Composer: "λ ", ComposerHeight: 1})
		plain := ansi.Strip(frame)
		assert.Contains(t, plain, "$ touch /long-path/")
		if width > len(cmd)+10 {
			assert.Contains(t, plain, "$ "+cmd)
		} else {
			assert.Contains(t, plain, "…")
			assert.NotContains(t, plain, "$ "+cmd)
		}
		for row := range strings.SplitSeq(frame, "\n") {
			assert.LessOrEqual(t, ansi.StringWidth(row), width)
		}
	}
}

// TestApprovalEscapesControls: the model writes a prompt's text, so a
// terminal sequence or bidirectional override in it shows as an escape and
// never reaches the terminal, on the desktop and the shell panel alike.
func TestApprovalEscapesControls(t *testing.T) {
	const why = "tidy notes\x1b[2J\x1b]8;;https://example.invalid\x07link\u009b31m"
	for _, request := range []session.ApprovalRequested{
		{ID: "cu", ComputerUse: true, Command: "Allow Computer Use from this command?\n\"python3 notes.py‮\"", Justification: why},
		{ID: "sh", Command: "echo hi\x1b[8m", Justification: why, ProposedPrefix: []string{"echo\x1b[31m"}},
	} {
		raw := screenAt(apply(base(), request), "", 120)
		for _, bad := range []string{"\x1b[2J", "\x1b]8;;https", "\x07", "\u009b", "‮", "\x1b[8m", "\x1b[31m"} {
			assert.NotContains(t, raw, bad, request.ID)
		}
		plain := ansi.Strip(raw)
		assert.Contains(t, plain, "␛[2J", request.ID)
		assert.Contains(t, plain, "⟨U+009B⟩31m", request.ID)
	}
}

// TestToolLineEscapesControls: a Bash call's command reaches its
// transcript line with controls escaped, as the approval shows it.
func TestToolLineEscapesControls(t *testing.T) {
	s := apply(base(), core.ToolCalled{CallID: "c1", Name: state.BashToolName, Arguments: `{"command":"echo \u001b[2J\u001b]0;pwned\u0007 hi"}`})
	raw := screenAt(s, "", 80)
	assert.NotContains(t, raw, "\x1b[2J")
	assert.NotContains(t, raw, "\x1b]0;")
	assert.Contains(t, ansi.Strip(raw), "␛[2J␛]0;pwned␇ hi")
}
