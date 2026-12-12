package embedded

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uagent/core"
	"github.com/viktordanov/uah-core/harness/inbox"
	"github.com/viktordanov/uah-core/harness/sessionstore/localfile"

	uahsession "github.com/viktordanov/uah/internal/session"
)

func TestRetryWakesIdentity(t *testing.T) {
	store, err := localfile.New(t.TempDir())
	require.NoError(t, err)
	_, err = store.Create(t.Context(), "s")
	require.NoError(t, err)
	wake := func(id string) core.UserInput {
		return core.UserInput{ID: uahsession.InjectedIDPrefix + id, Text: "<subagent_notification>identical</subagent_notification>"}
	}
	old, a, b, conflict, repeat := wake("old"), wake("a"), wake("b"), wake("conflict"), wake("repeat")
	w := &wiring{}
	require.NoError(t, w.recordInputs(t.Context(), store, "s", []core.UserInput{old}, "high"))
	stop, err := controlInput(inbox.ControlMessage{Mode: inbox.StopWhenIdle})
	require.NoError(t, err)
	require.NoError(t, store.AppendInput(t.Context(), "s", stop))
	paste := core.UserInput{ID: "user", Text: a.Text}
	other := conflict
	other.Text += "changed"
	for _, attempt := range [][]core.UserInput{{a, conflict, repeat}, {a, b, paste, other}} {
		require.NoError(t, w.recordInputs(t.Context(), store, "s", attempt, "high"))
	}
	restored, err := store.Resume(t.Context(), "s")
	require.NoError(t, err)
	messages := []core.UserInput{old, b, a, conflict, repeat, repeat, paste}
	retry, keep, err := retryWakes(t.Context(), store, "s", restored.ExternalInputIDs, messages)
	require.NoError(t, err)
	require.Len(t, retry, 2)
	require.Equal(t, inbox.ID(a.ID), retry[0].Data.(inbox.Input).ID)
	require.Equal(t, inbox.ID(b.ID), retry[1].Data.(inbox.Input).ID)
	require.Equal(t, []core.UserInput{old, conflict, repeat, repeat, paste}, keep)
}
