package embedded

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uagent/core"

	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/contextprep"
)

// A preparation can finish just before the loop accepts a withdrawal.
// A result that never reaches delivery must not change any live fact.
func TestPreparedWithdrawCompleted(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(root, "api"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(root, "api", "AGENTS.md"), []byte("early rule"), 0o600))
	getenv := func(string) string { return "" }
	req := core.Request{SessionID: "s", Workspace: root}
	w := wiring{e: New(Config{ContextPreparation: true, Getenv: getenv}), getenv: getenv, mode: &modeCell{mode: approval.ModeWorkspace}}
	state := &preparedState{opened: true, known: map[string]string{}, source: w.ruleSource(req)}
	w.prepared = state
	w.liveInput(req)(t.Context(), &core.UserInput{ID: "first", Text: "consider api/one.go"})
	assert.Empty(t, state.paths)
	assert.Empty(t, state.known)
	assert.Empty(t, state.delivered)
	assert.Empty(t, state.recent.Indices())
	assert.Empty(t, state.lastProject.text)

	// A patch can deliver its own notice between preparation and
	// submission. Committing only the new steer must preserve it.
	state.paths = []string{"previous/main.go"}
	batch := w.liveInput(req)(t.Context(), &core.UserInput{ID: "second", Text: "consider api/two.go"})
	topic := contextprep.DirectoryPrefix + filepath.Join(root, "other")
	state.recordPatch(ruleUpdate{text: contextprep.Update(topic, "a later patch"), version: "accepted"}, 0)
	state.paths = nil // the later notice evicted the old task paths
	require.NotNil(t, batch.commit)
	batch.commit()
	assert.Equal(t, []string{"api/two.go"}, state.paths)
	assert.Equal(t, refreshAfterPatch, state.known[topic])
	assert.NotEmpty(t, state.known[contextprep.DirectoryPrefix+filepath.Join(root, "api")])
}
