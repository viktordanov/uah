package bubble

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/internal/tui/state"
	"github.com/viktordanov/uah/internal/tui/term"
)

func TestApprovalResizeSameGrid(t *testing.T) {
	m := New(t.Context(), Deps{})
	m.w, m.h = 80, 24
	m.st, _ = state.Reduce(m.st, session.ApprovalRequested{ID: "desktop", ComputerUse: true, Command: "click",
		ComputerAccess: approval.ComputerAccess{ID: "com.example", Always: true}})
	m.View().OnDraw()
	pageUpdate(&m, term.KeyPressMsg{Code: 'a'})
	m.View().OnDraw()
	a, _ := m.st.PendingApproval()
	require.Equal(t, approval.ApproveAppAlways, a.Selected)
	pageUpdate(&m, term.WindowSizeMsg{Width: 80, Height: 24})
	pageUpdate(&m, term.KeyPressMsg{Code: term.KeyEnter})
	a, _ = m.st.PendingApproval()
	require.Empty(t, a.Selected)
	require.False(t, a.Answered)
}

func TestApprovalResizeRoundTrip(t *testing.T) {
	m := New(t.Context(), Deps{})
	m.w, m.h = 80, 24
	m.st, _ = state.Reduce(m.st, session.ApprovalRequested{ID: "prefix", Command: "git show", ProposedPrefix: []string{"git", "show"}})
	previous := m.View()
	previous.OnDraw()
	pageUpdate(&m, term.WindowSizeMsg{Width: 40, Height: 10})
	pageUpdate(&m, term.WindowSizeMsg{Width: 80, Height: 24})
	previous.OnDraw() // a callback retained by the old view cannot rearm it
	pageUpdate(&m, term.KeyPressMsg{Code: 's'})
	a, _ := m.st.PendingApproval()
	require.False(t, a.Answered)
	m.View().OnDraw()
	pageUpdate(&m, term.KeyPressMsg{Code: 's'})
	a, _ = m.st.PendingApproval()
	require.True(t, a.Answered)
}

func TestCommandApprovalPreview(t *testing.T) {
	for _, h := range []int{24, 60} {
		m := New(t.Context(), Deps{})
		m.w, m.h = 80, h
		m.st, _ = state.Reduce(m.st, session.ApprovalRequested{
			ID: "multi", Command: strings.Repeat("echo line\n", 40), Justification: "test preview",
		})
		v := m.View()
		text := ansi.Strip(v.Content)
		require.Equal(t, 8, strings.Count(text, "echo line"))
		require.Contains(t, text, "…")
		require.NotContains(t, text, "PgDn")
		v.OnDraw()
		next, _ := m.onKey(term.KeyPressMsg{Code: 'y'})
		a, _ := next.(Model).st.PendingApproval()
		require.True(t, a.Answered)
	}
}

func TestCommandApprovalPages(t *testing.T) {
	for _, key := range []rune{'y', 's', 'w', 'a'} {
		t.Run(string(key), func(t *testing.T) {
			m := New(t.Context(), Deps{})
			m.w, m.h = 80, 24
			literal := strings.Repeat("z", 2048) + "END"
			req := session.ApprovalRequested{ID: "long", Command: "echo " + literal}
			want := approval.Approve
			switch key {
			case 'y', 's':
				req.ProposedPrefix = []string{"echo", literal}
				if key == 's' {
					want = approval.ApprovePrefix
				}
			case 'w':
				req.GrantRoot, want = "/"+literal, approval.ApproveGrant
			case 'a':
				req.MCPTool, want = "tool_"+literal, approval.ApproveTool
			}
			if key != 'y' {
				m.st, _ = state.Reduce(m.st, session.ApprovalRequested{ID: "prior"})
				m.st, _ = state.Reduce(m.st, session.ApprovalResolved{ID: "prior", Decision: approval.Decline})
			}
			m.st, _ = state.Reduce(m.st, req)
			press := func(k rune) {
				next, _ := m.onKey(term.KeyPressMsg{Code: k})
				m = next.(Model)
			}
			var pages strings.Builder
			for i := 0; ; i++ {
				require.Less(t, i, 10)
				v := m.View()
				text := ansi.Strip(v.Content)
				require.LessOrEqual(t, strings.Count(text, "\n")+1, m.h)
				if i == 0 {
					require.Contains(t, text, "PgDn")
				}
				pages.WriteString(text)
				press(key)
				a, _ := m.st.PendingApproval()
				require.False(t, a.Answered, "page not yet drawn")
				require.Empty(t, a.Selected)
				v.OnDraw()
				if strings.Contains(text, "Yes, proceed") {
					break
				}
				press(key)
				press(term.KeyPgDown)
			}
			require.Equal(t, 4096, strings.Count(pages.String(), "z"), "complete command and grant target")
			press(key)
			if key != 'y' {
				a, _ := m.st.PendingApproval()
				require.Equal(t, want, a.Selected)
				m.View().OnDraw()
				press(term.KeyPgUp)
				a, _ = m.st.PendingApproval()
				require.Empty(t, a.Selected)
				m.View().OnDraw()
				press(term.KeyPgDown)
				m.View().OnDraw()
				press(key)
				m.View().OnDraw()
				press(term.KeyEnter)
			}
			a, _ := m.st.PendingApproval()
			require.True(t, a.Answered)
		})
	}
}
