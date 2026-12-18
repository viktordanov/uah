package bubble_test

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/internal/tui/bubble"
	"github.com/viktordanov/uah/internal/tui/state"
	"github.com/viktordanov/uah/internal/tui/term"
)

func TestStartupPickerAcceptsFilterWhileLoading(t *testing.T) {
	d := start(t, bubble.Deps{Picker: true, Cwd: t.TempDir(), Sessions: func() ([]session.Info, error) {
		return []session.Info{
			{ID: "oldchat", Workspace: "/elsewhere", FirstPrompt: "ignore this"},
			{ID: "newchat", Workspace: "/elsewhere", FirstPrompt: "matched title"},
		}, nil
	}})
	// The driver has not delivered the list yet.
	require.Contains(t, d.view(), "Resume a session")
	assert.Contains(t, d.view(), "Loading sessions")
	assert.NotContains(t, d.view(), "Opening the session")
	d.typeText("match")
	d.key(term.KeyTab, 0)
	d.key(term.KeyEnter, 0)
	assert.Contains(t, d.view(), "filter: match")
	assert.Contains(t, d.view(), "all directories")
	d.waitFor("matched title")
	assert.NotContains(t, d.view(), "ignore this")
	assert.NotContains(t, d.view(), "Loading sessions")
	d.key('c', term.ModCtrl)
	d.waitQuit()
}

func TestStartupPickerErrorKeepsAnExit(t *testing.T) {
	d := start(t, bubble.Deps{Picker: true, Sessions: func() ([]session.Info, error) {
		return []session.Info{{ID: "partial", FirstPrompt: "incomplete entry"}}, errors.New("list failed")
	}})
	d.waitFor("list failed")
	assert.NotContains(t, d.view(), "incomplete entry")
	assert.Contains(t, d.view(), "Resume a session")
	assert.NotContains(t, d.view(), "Loading sessions")
	d.key('c', term.ModCtrl)
	d.waitQuit()
}

func TestStartupPickerIgnoresLateResult(t *testing.T) {
	s := state.State{Mode: state.ModePicker, Picker: state.Picker{Loading: true}}
	s, eff := state.Reduce(s, state.PickerCancel{})
	require.Equal(t, []state.Effect{state.EffOpenSession{}}, eff)
	s, _ = state.Reduce(s, state.SessionsLoaded{Startup: true, Sessions: []session.Info{{ID: "too-late"}}})
	assert.Equal(t, state.ModeChat, s.Mode)
	assert.Empty(t, s.Picker.Sessions)
}
