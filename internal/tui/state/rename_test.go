package state_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/internal/tui/state"
)

// TestReduce_RenameCommand: /rename <name> asks the session for the name,
// even while the agent works; /rename alone clears a name, and says how to
// set one when there is none.
func TestReduce_RenameCommand(t *testing.T) {
	_, effects := apply(opened(), state.Submit{Text: "/rename login bug"})
	assert.Equal(t, []state.Effect{state.EffRename{Name: "login bug"}}, effects)

	busy, _ := apply(opened(), session.InputQueued{At: t0, Input: core.UserInput{ID: "m1", Text: "work"}})
	_, effects = apply(busy, state.Submit{Text: "/rename login bug"})
	assert.Equal(t, []state.Effect{state.EffRename{Name: "login bug"}}, effects, "renaming works while the agent works")

	got, effects := apply(opened(), state.Submit{Text: "/rename"})
	assert.Empty(t, effects, "nothing to clear")
	assert.Contains(t, got.Items[len(got.Items)-1].Text, "/rename <name>")

	named, _ := apply(opened(), session.Renamed{At: t0, Name: "login bug"})
	_, effects = apply(named, state.Submit{Text: "/rename"})
	assert.Equal(t, []state.Effect{state.EffRename{}}, effects, "alone, it clears the name")
}

// TestReduce_SessionName: the session's events keep the name, which the
// window title shows; another session's opening replaces it.
func TestReduce_SessionName(t *testing.T) {
	s := opened()
	s.Title = true
	s, _ = apply(s, session.Renamed{At: t0, Name: "login bug"})
	assert.Equal(t, "login bug", s.SessionName)
	assert.Contains(t, s.Items[len(s.Items)-1].Text, "Session renamed to login bug")
	assert.Equal(t, "uah · workspace · login bug", s.WindowTitle())

	s, _ = apply(s, session.Renamed{At: t0})
	assert.Empty(t, s.SessionName)
	assert.Contains(t, s.Items[len(s.Items)-1].Text, "Session name cleared")
	assert.Equal(t, "uah · workspace", s.WindowTitle())

	s, _ = apply(s, session.SessionOpened{At: t0, ID: "sess-2", Settings: settings(), Name: "resumed name"})
	assert.Equal(t, "resumed name", s.SessionName, "a resume shows the kept name")
	s, _ = apply(s, session.SessionOpened{At: t0, ID: "sess-3", Settings: settings()})
	assert.Empty(t, s.SessionName, "a new session has no name")
}

// TestPicker_FilterMatchesName: typing a session's name in the picker
// finds it.
func TestPicker_FilterMatchesName(t *testing.T) {
	infos := []session.Info{
		{ID: "aaaa1111", FirstPrompt: "fix the failing test", Name: "Login Bug", LastActivity: t0},
		{ID: "bbbb2222", FirstPrompt: "summarize", LastActivity: t0},
	}
	s, _ := apply(opened(), state.SessionsLoaded{Sessions: infos, Local: infos})
	s, _ = apply(s, state.PickerType{Text: "login"})
	got := s.Picker.Filtered()
	if assert.Len(t, got, 1) {
		assert.Equal(t, "aaaa1111", got[0].ID)
	}
}

// TestMenu_RenameEnter: enter on /rename in the menu leaves room for a name
// instead of clearing one, and a second enter clears it.
func TestMenu_RenameEnter(t *testing.T) {
	named, _ := apply(opened(), session.Renamed{At: t0, Name: "login bug"})
	_, effects := apply(named, state.MenuAccept{Draft: "/rename"})
	assert.Equal(t, []state.Effect{state.EffSetDraft{Text: "/rename "}}, effects)
	assert.False(t, named.MenuOpen("/rename "), "no menu after the space")
	_, effects = apply(named, state.Submit{Text: "/rename "})
	assert.Equal(t, []state.Effect{state.EffRename{}}, effects)
}
