package bubble

import (
	"testing"

	"github.com/stretchr/testify/assert"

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
		next, _ := m.onKey(term.KeyPressMsg{Code: tc.key, Text: string(tc.key)})
		got, _ := next.(Model).st.PendingApproval()
		assert.Equal(t, tc.answered, got.Answered, "key %c, session=%v always=%v", tc.key, tc.session, tc.always)
	}
}

func TestComputerApprovalRequiresRoom(t *testing.T) {
	m := New(t.Context(), Deps{})
	m.w, m.h = 40, 6
	m.st, _ = state.Reduce(m.st, session.ApprovalRequested{
		ID: "app", ComputerUse: true, Command: "Press Return",
		ComputerAccess: approval.ComputerAccess{ID: "com.apple.Notes", Session: true, Always: true},
	})
	for _, k := range "ysan" {
		next, _ := m.onKey(term.KeyPressMsg{Code: k, Text: string(k)})
		got, _ := next.(Model).st.PendingApproval()
		assert.Equal(t, k == 'n', got.Answered, "key %c", k)
	}
}
