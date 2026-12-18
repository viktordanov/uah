package bubble_test

import (
	"context"
	"errors"
	"io"
	"testing"
	"time"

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

func TestStartupPickerOpenFailure(t *testing.T) {
	for _, tc := range []struct {
		name string
		key  rune
		want string
	}{{"select", term.KeyEnter, "picked"}, {"new", term.KeyEscape, ""}} {
		t.Run(tc.name, func(t *testing.T) {
			opened := make(chan string, 1)
			d := start(t, bubble.Deps{Picker: true, Sessions: func() ([]session.Info, error) {
				return []session.Info{{ID: "picked", FirstPrompt: "test conversation"}}, nil
			}, OpenPaged: func(_ context.Context, id string) (*session.Session, session.HistoryPage, error) {
				opened <- id
				return nil, session.HistoryPage{}, errors.New("missing policy file")
			}})
			d.waitFor("test conversation")
			d.key(tc.key, 0)
			d.waitQuit()
			require.Len(t, opened, 1)
			require.Equal(t, tc.want, <-opened)
		})
	}
}

func TestFirstOpenReturnsSetupError(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	in, writer := io.Pipe()
	defer in.Close()
	defer writer.Close()
	missing := errors.New("missing policy file")
	_, err := bubble.Run(ctx, bubble.Deps{
		Terminal: term.Options{In: in, Out: io.Discard, Width: 100, Height: 30},
		Open: func(context.Context, string) (*session.Session, []session.LoadedRun, error) {
			return nil, nil, missing
		},
	})
	require.ErrorIs(t, err, missing)
}
