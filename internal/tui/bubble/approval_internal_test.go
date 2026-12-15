package bubble

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/internal/tui/state"
	"github.com/viktordanov/uah/internal/tui/term"
)

// The same keys can save a command prefix or an MCP tool. An app prompt
// must send the right scope to the session, or wait if it isn't offered.
func TestComputerApprovalKeys(t *testing.T) {
	for _, tc := range []struct {
		key             rune
		session, always bool
		answered        bool
	}{
		{'y', false, false, true},
		{'s', true, false, true},
		{'s', false, true, false},
		{'a', false, true, true},
		{'a', true, false, false},
		{'n', true, true, true},
	} {
		m := New(t.Context(), Deps{})
		m.w, m.h = 18, 23
		m.st, _ = state.Reduce(m.st, session.ApprovalRequested{
			ID: "app", ComputerUse: true,
			ComputerAccess: approval.ComputerAccess{ID: "com.apple.Notes", Session: tc.session, Always: tc.always},
		})
		m.View().OnDraw()
		next, _ := m.onKey(term.KeyPressMsg{Code: tc.key, Text: string(tc.key)})
		if tc.key != 'n' {
			m = next.(Model)
			pending, _ := m.st.PendingApproval()
			assert.False(t, pending.Answered, "scope alone must not grant access")
			// A second press of the same key can be an unmarked repeat.
			m.View().OnDraw()
			next, _ = m.onKey(term.KeyPressMsg{Code: tc.key, Text: string(tc.key)})
			pending, _ = next.(Model).st.PendingApproval()
			assert.False(t, pending.Answered)
			next, _ = m.onKey(term.KeyPressMsg{Code: term.KeyEnter})
		}
		got, _ := next.(Model).st.PendingApproval()
		assert.Equal(t, tc.answered, got.Answered, "key %c, session=%v always=%v", tc.key, tc.session, tc.always)
	}
}

func TestComputerApprovalBehindPicker(t *testing.T) {
	t.Run("hidden on arrival", func(t *testing.T) { testHiddenApproval(t, false) })
	t.Run("overlay write failed", func(t *testing.T) { testHiddenApproval(t, true) })
}

func testHiddenApproval(t *testing.T, failedWrite bool) {
	t.Helper()
	m := New(t.Context(), Deps{})
	m.w, m.h = 80, 24
	m.st.SessionID = "current"
	m.st, _ = state.Reduce(m.st, session.ApprovalRequested{
		ID: "pending", ComputerUse: true, Command: "Read Notes",
		ComputerAccess: approval.ComputerAccess{ID: "com.apple.Notes", Session: true, Always: true},
	})
	if failedWrite {
		m.View().OnDraw()
	}
	m.st, _ = state.Reduce(m.st, state.SessionsLoaded{})
	picker := m.View()
	assert.NotContains(t, picker.Content, "Read Notes")
	if failedWrite {
		picker.OnDrawFailed()
	} else {
		picker.OnDraw()
	}
	next, _ := m.onKey(term.KeyPressMsg{Code: term.KeyEsc})
	m = next.(Model)
	assert.Equal(t, state.ModeChat, m.st.Mode)
	for _, k := range "ysa" {
		next, _ = m.onKey(term.KeyPressMsg{Code: k, Text: string(k)})
		a, _ := next.(Model).st.PendingApproval()
		assert.False(t, a.Answered, "key %c arrived before the approval frame", k)
	}
	panel := m.View()
	assert.Contains(t, panel.Content, "Read Notes")
	panel.OnDraw()
	next, _ = m.onKey(term.KeyPressMsg{Code: 'y', Text: "y"})
	confirmOnce(t, next.(Model))
}

func TestApprovalRequiresCurrentFrame(t *testing.T) {
	m := New(t.Context(), Deps{})
	m.w, m.h = 80, 24
	m.st, _ = state.Reduce(m.st, session.ApprovalRequested{ID: "desktop", ComputerUse: true, Command: "Read Notes"})
	m.st, _ = state.Reduce(m.st, session.ApprovalRequested{ID: "other", Command: "ls"})
	m.View().OnDraw()
	m.st, _ = state.Reduce(m.st, session.ApprovalResolved{ID: "desktop", Decision: approval.Decline})
	press := func(at time.Time) bool {
		next, _ := m.onKey(term.KeyPressMsg{Code: 'y', Text: "y", ReceivedAt: at})
		a, _ := next.(Model).st.PendingApproval()
		return a.Answered
	}
	assert.False(t, press(time.Time{}))
	m.View().OnDraw()
	draw := m.drawnApproval.since
	next, _ := m.onKey(term.KeyPressMsg{Code: 'y', Text: "y", ReceivedAt: draw.Add(time.Second), Ambiguous: true})
	a, _ := next.(Model).st.PendingApproval()
	assert.False(t, a.Answered, "a deferred key cannot borrow a later read's timestamp")
	assert.False(t, press(draw.Add(-time.Nanosecond)))
	assert.False(t, press(draw), "clock precision cannot establish which event came first")
	m.View().OnDraw()
	next, _ = m.onKey(term.KeyPressMsg{Code: 'y', ReceivedAt: draw.Add(time.Nanosecond)})
	confirmOnce(t, next.(Model))
}

func TestShortCommandApproval(t *testing.T) {
	m := New(t.Context(), Deps{})
	m.w, m.h = 80, 9
	m.st, _ = state.Reduce(m.st, session.ApprovalRequested{ID: "other", Command: "echo visible"})
	panel := m.View()
	assert.Contains(t, panel.Content, "echo visible")
	panel.OnDraw()
	m.h = 2
	tiny := m.View()
	tiny.OnDraw()
	next, _ := m.onKey(term.KeyPressMsg{Code: 'y', Text: "y"})
	a, _ := next.(Model).st.PendingApproval()
	assert.False(t, a.Answered)
}

func TestApprovalLayoutProbe(t *testing.T) {
	m := New(t.Context(), Deps{})
	m.w, m.h = 80, 24
	m.st, _ = state.Reduce(m.st, session.ApprovalRequested{ID: "desktop", ComputerUse: true, Command: "Read Notes"})
	m.View().OnDraw()
	m.scrollStep(state.ScrollBy{Lines: 1})
	next, _ := m.onKey(term.KeyPressMsg{Code: 'y', Text: "y"})
	confirmOnce(t, next.(Model))
}

func TestComputerApprovalFailedPanelDraw(t *testing.T) {
	m := New(t.Context(), Deps{})
	m.w, m.h = 80, 26
	m.st, _ = state.Reduce(m.st, session.ApprovalRequested{
		ID: "pending", ComputerUse: true, Command: "Press Return",
		ComputerAccess: approval.ComputerAccess{ID: "com.apple.Notes", Session: true, Always: true},
	})
	first := m.View()
	first.OnDraw()
	m.composer.Paste(strings.Repeat("line\n", 9))
	second := m.View()
	assert.NotEqual(t, first.Content, second.Content)
	second.OnDrawFailed() // only part of the frame reached the terminal.
	for _, k := range "ysa" {
		next, _ := m.onKey(term.KeyPressMsg{Code: k, Text: string(k)})
		a, _ := next.(Model).st.PendingApproval()
		assert.False(t, a.Answered)
	}
	m.View().OnDraw()
	next, _ := m.onKey(term.KeyPressMsg{Code: 'y', Text: "y"})
	confirmOnce(t, next.(Model))
}

func TestComputerApprovalPages(t *testing.T) {
	m := New(t.Context(), Deps{})
	m.w, m.h = 48, 16
	m.st, _ = state.Reduce(m.st, session.ApprovalRequested{
		ID: "text", ComputerUse: true, Command: `In "Notes" type "` + strings.Repeat("x", 700) + `END"`,
		Justification:  "Permission warning",
		ComputerAccess: approval.ComputerAccess{ID: "com.apple.Notes", Session: true, Always: true},
	})
	view := func() string {
		v := m.View()
		v.OnDraw()
		return ansi.Strip(v.Content)
	}
	press := func(key rune) {
		next, _ := m.onKey(term.KeyPressMsg{Code: key})
		m = next.(Model)
	}
	first := view()
	assert.Contains(t, first, `In "Notes" type`)
	assert.Contains(t, first, "PgDn")
	assert.NotContains(t, first, "Allow once")
	for range 6 {
		press(term.KeyPgDown)
	}
	press('y')
	a, _ := m.st.PendingApproval()
	assert.False(t, a.Answered)
	assert.NotEqual(t, first, view())
	press(term.KeyPgUp)
	assert.Equal(t, first, view())
	press(term.KeyPgDown)
	view()
	press(term.KeyPgDown)
	press('y')
	a, _ = m.st.PendingApproval()
	assert.False(t, a.Answered, "the final page has not been drawn")
	last := view()
	assert.Contains(t, last, "com.apple.Notes")
	assert.Contains(t, last, "Permission warning")
	assert.Contains(t, last, "Allow once")
	resized, _ := m.onSize(term.WindowSizeMsg{Width: 42, Height: 16})
	smaller := resized.(Model)
	assert.Contains(t, ansi.Strip(smaller.View().Content), `In "Notes" type`)
	assert.NotContains(t, ansi.Strip(smaller.View().Content), "Allow once")
	view() // redraw at the original size
	press('y')
	assert.Contains(t, view(), "Enter")
	press(term.KeyEnter)
	a, _ = m.st.PendingApproval()
	assert.True(t, a.Answered)
	m.st, _ = state.Reduce(m.st, session.ApprovalResolved{ID: "text", Decision: approval.Approve})
	m.st, _ = state.Reduce(m.st, session.ApprovalRequested{ID: "next", ComputerUse: true, Command: a.Command, ComputerAccess: a.ComputerAccess})
	assert.Contains(t, view(), `In "Notes" type`)
	assert.NotContains(t, view(), "Allow once")
}

func TestComputerApprovalRequiresRoom(t *testing.T) {
	m := New(t.Context(), Deps{})
	m.w, m.h = 40, 6
	m.st, _ = state.Reduce(m.st, session.ApprovalRequested{
		ID: "app", ComputerUse: true, Command: "Press Return",
		ComputerAccess: approval.ComputerAccess{ID: "com.apple.Notes", Session: true, Always: true},
	})
	m.View().OnDraw()
	for _, k := range "ysan" {
		next, _ := m.onKey(term.KeyPressMsg{Code: k, Text: string(k)})
		got, _ := next.(Model).st.PendingApproval()
		assert.Equal(t, k == 'n', got.Answered, "key %c", k)
	}
}

func confirmOnce(t *testing.T, m Model) {
	t.Helper()
	a, _ := m.st.PendingApproval()
	assert.False(t, a.Answered)
	v := m.View()
	assert.Contains(t, v.Content, "Enter")
	v.OnDraw()
	next, _ := m.onKey(term.KeyPressMsg{Code: term.KeyEnter})
	a, _ = next.(Model).st.PendingApproval()
	assert.True(t, a.Answered)
}

func TestComputerApprovalHeldKey(t *testing.T) {
	m := New(t.Context(), Deps{})
	m.w, m.h = 80, 24
	press := func(key rune, repeat bool) {
		next, _ := m.onKey(term.KeyPressMsg{Code: key, IsRepeat: repeat})
		m = next.(Model)
	}
	answered := func() bool { a, _ := m.st.PendingApproval(); return a.Answered }
	for _, id := range []string{"first", "second"} {
		m.st, _ = state.Reduce(m.st, session.ApprovalRequested{ID: id, ComputerUse: true, ComputerAccess: approval.ComputerAccess{ID: "com.test", Always: true}})
		m.View().OnDraw()
		press('a', true)
		m.View().OnDraw()
		press(term.KeyEnter, false)
		assert.False(t, answered(), "reported repeats must not select")
		press('a', false)
		press(term.KeyEnter, false)
		assert.False(t, answered(), "confirmation has not been drawn")
		v := m.View()
		assert.Contains(t, ansi.Strip(v.Content), "Enter")
		v.OnDraw()
		press('a', false)
		press(term.KeyEnter, true)
		assert.False(t, answered())
		press('n', false)
		assert.True(t, answered())
		m.st, _ = state.Reduce(m.st, session.ApprovalResolved{ID: id, Decision: approval.Decline})
	}
}

func TestApprovalRepeatAfterDesktopWithdrawal(t *testing.T) {
	for _, key := range "ayspw" {
		t.Run(string(key), func(t *testing.T) {
			m := New(t.Context(), Deps{})
			m.w, m.h = 100, 30
			m.st, _ = state.Reduce(m.st, session.ApprovalRequested{
				ID: "app", ComputerUse: true, ComputerAccess: approval.ComputerAccess{ID: "com.test", Always: true},
			})
			next := session.ApprovalRequested{ID: "next", Command: "check"}
			switch key {
			case 'a':
				next.MCPTool = "mcp__test__check"
			case 's', 'p':
				next.ProposedPrefix = []string{"check"}
			case 'w':
				next.GrantRoot = "/tmp"
			}
			m.st, _ = state.Reduce(m.st, next)
			m.View().OnDraw()
			selected, _ := m.onKey(term.KeyPressMsg{Code: 'a'})
			m = selected.(Model)
			m.st, _ = state.Reduce(m.st, session.ApprovalResolved{ID: "app", Decision: approval.Decline})
			m.View().OnDraw()
			msg := term.KeyPressMsg{Code: key, IsRepeat: true, ReceivedAt: m.drawnApproval.since.Add(time.Second)}
			held, _ := m.onKey(msg)
			m = held.(Model)
			a, _ := m.st.PendingApproval()
			require.Equal(t, "next", a.ID)
			require.False(t, a.Answered, "a repeat arriving after redraw must not grant access")
			for range 3 {
				msg.IsRepeat = false
				msg.ReceivedAt = m.drawnApproval.since.Add(10 * time.Second)
				fresh, _ := m.onKey(msg)
				m = fresh.(Model)
				a, _ = m.st.PendingApproval()
				require.False(t, a.Answered, "a held key may arrive as ordinary presses")
				require.NotEmpty(t, a.Selected)
				m.View().OnDraw()
			}
			confirmOnce(t, m)
		})
	}
}

func TestCommandApprovalAfterPromptGap(t *testing.T) {
	m := New(t.Context(), Deps{})
	m.w, m.h = 100, 30
	for i, id := range []string{"first", "later", "after submit"} {
		if i == 2 {
			m.st, _ = state.Reduce(m.st, state.Submit{Text: "new request"})
		}
		m.st, _ = state.Reduce(m.st, session.ApprovalRequested{ID: id, Command: "check"})
		m.View().OnDraw()
		next, _ := m.onKey(term.KeyPressMsg{Code: 'y'})
		m = next.(Model)
		a, _ := m.st.PendingApproval()
		require.Equal(t, i != 1, a.Answered)
		m.st, _ = state.Reduce(m.st, session.ApprovalResolved{ID: id, Decision: approval.Decline})
	}
}

func TestComputerApprovalCorrection(t *testing.T) {
	for _, tc := range []struct {
		name string
		key  term.KeyPressMsg
	}{
		{"before redraw", term.KeyPressMsg{Code: 'y'}},
		{"ambiguous read", term.KeyPressMsg{Code: 'y', Ambiguous: true}},
		{"queued", term.KeyPressMsg{Code: 's', ReceivedAt: time.Unix(1, 0)}},
		{"repeat", term.KeyPressMsg{Code: 's', IsRepeat: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := New(t.Context(), Deps{})
			m.w, m.h = 80, 24
			m.st, _ = state.Reduce(m.st, session.ApprovalRequested{ID: "app", ComputerUse: true, ComputerAccess: approval.ComputerAccess{ID: "com.test", Session: true, Always: true}})
			press := func(msg term.KeyPressMsg) { next, _ := m.onKey(msg); m = next.(Model) }
			m.View().OnDraw()
			press(term.KeyPressMsg{Code: 'a'})
			a, _ := m.st.PendingApproval()
			assert.Equal(t, approval.ApproveAppAlways, a.Selected)
			if tc.name != "before redraw" {
				m.View().OnDraw()
			}
			press(tc.key)
			m.View().OnDraw()
			press(term.KeyPressMsg{Code: term.KeyEnter})
			a, _ = m.st.PendingApproval()
			assert.Empty(t, a.Selected)
			assert.False(t, a.Answered)
			press(term.KeyPressMsg{Code: 'y'})
			confirmOnce(t, m)
		})
	}
}

func TestComputerApprovalResizeCorrection(t *testing.T) {
	m := New(t.Context(), Deps{})
	m.w, m.h = 110, 36
	m.st, _ = state.Reduce(m.st, session.ApprovalRequested{
		ID: "text", ComputerUse: true, Command: strings.Repeat("x", 700),
		ComputerAccess: approval.ComputerAccess{ID: "com.test", Always: true},
	})
	resize := func(w, h int) {
		next, _ := m.onSize(term.WindowSizeMsg{Width: w, Height: h})
		m = next.(Model)
		m.View().OnDraw()
	}
	press := func(key rune) { next, _ := m.onKey(term.KeyPressMsg{Code: key}); m = next.(Model) }
	m.View().OnDraw()
	press('a')
	a, _ := m.st.PendingApproval()
	require.Equal(t, approval.ApproveAppAlways, a.Selected)
	resize(48, 16)
	require.Contains(t, m.View().Content, "PgDn")
	press('y')
	resize(110, 36)
	press(term.KeyEnter)
	a, _ = m.st.PendingApproval()
	assert.Empty(t, a.Selected)
	assert.False(t, a.Answered)

	m.st, _ = state.Reduce(m.st, session.ApprovalResolved{ID: "text", Decision: approval.Decline})
	m.st, _ = state.Reduce(m.st, session.ApprovalRequested{ID: "tool", Command: "check", MCPTool: "check"})
	m.View().OnDraw()
	press('a')
	resize(90, 30)
	press(term.KeyEnter)
	a, _ = m.st.PendingApproval()
	assert.Empty(t, a.Selected)
	assert.False(t, a.Answered)
}
