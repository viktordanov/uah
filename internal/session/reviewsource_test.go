package session_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/codereview"
	"github.com/viktordanov/uah/internal/session"
)

func TestPickerRecognizesPreviousReviews(t *testing.T) {
	dir := t.TempDir()
	sessions := filepath.Join(dir, "sessions")
	require.NoError(t, os.MkdirAll(sessions, 0o700))
	handoff := codereview.ExitMessage(codereview.Output{OverallExplanation: "Try a different checkout."}, false)
	old := session.Sidecar{Source: session.SourceRun, Workspace: dir, Held: []string{handoff}}
	for id, sc := range map[string]session.Sidecar{
		"old":      old,
		"script":   {Source: session.SourceRun, FirstPrompt: "regular task", Held: []string{handoff}},
		"prior":    {Source: session.SourceRun, LastSequence: 2, Held: []string{handoff}},
		"stopped":  {Source: session.SourceRun, Held: []string{codereview.ExitMessage(codereview.Output{}, true)}},
		"chat":     {Source: session.SourceTUI, Held: []string{handoff}},
		"reviewer": {Source: session.SourceSubagent, Parent: "old", Review: true, Held: []string{handoff}},
		"exec":     {Source: session.SourceRun, Held: []string{"a shell record"}},
	} {
		data, err := json.Marshal(sc)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(sessions, id+".uah.json"), data, 0o600))
	}
	list := func() map[string]string {
		infos, err := session.WithHistory(dir, nil)
		require.NoError(t, err)
		got := map[string]string{}
		for _, in := range session.Interactive(infos) {
			got[in.ID] = in.Source
			assert.NotContains(t, in.FirstPrompt, "<user_action>")
		}
		return got
	}
	assert.Equal(t, map[string]string{"old": "review", "stopped": "review", "chat": "tui"}, list())
	sc, found, err := session.ReadSidecar(sessions, "old")
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, old, sc, "listing should be read-only")
	eng := newFakeEngine(fakeCaps{})
	s, err := session.Open(t.Context(), eng, session.Options{ID: "old", Resumed: true, Source: session.SourceTUI, Settings: settings(), SessionsDir: sessions})
	require.NoError(t, err)
	require.NoError(t, s.Close())
	sc, _, err = session.ReadSidecar(sessions, "old")
	require.NoError(t, err)
	assert.Equal(t, "review", sc.Source, "a later follow-up will consume the handoff")
	assert.Equal(t, old.Held, sc.Held)
}
