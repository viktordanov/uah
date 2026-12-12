package embedded

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uagent/core"
	"github.com/viktordanov/uah-core/harness/inbox"
	"github.com/viktordanov/uah-core/harness/sessionstore"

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
	w.liveInput(req)(t.Context(), &core.UserInput{ID: "first", Text: "consider api/one.go"}, "")
	assert.Empty(t, state.paths)
	assert.Empty(t, state.known)
	assert.Empty(t, state.delivered)
	assert.Empty(t, state.recent.Indices())
	assert.Empty(t, state.lastProject.text)

	// A patch can deliver its own notice between preparation and
	// submission. Committing only the new steer must preserve it.
	state.paths = []string{"previous/main.go"}
	batch := w.liveInput(req)(t.Context(), &core.UserInput{ID: "second", Text: "consider api/two.go"}, "")
	topic := contextprep.DirectoryPrefix + filepath.Join(root, "other")
	state.recordPatch(ruleUpdate{text: contextprep.Update(topic, "a later patch"), version: "accepted"}, 0)
	state.paths = nil // the later notice evicted the old task paths
	require.NotNil(t, batch.commit)
	batch.commit()
	assert.Equal(t, []string{"api/two.go"}, state.paths)
	assert.Equal(t, refreshRequired, state.known[topic])
	assert.NotEmpty(t, state.known[contextprep.DirectoryPrefix+filepath.Join(root, "api")])
}

// Preparation can finish before the session accepts a steer. If the
// original request answered in that interval, its task leaves the clear.
func TestPreparedContextAnswerBeforeAcceptance(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(root, "api"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(root, "api", "AGENTS.md"), []byte("original rule"), 0o600))
	getenv := func(string) string { return "" }
	req := core.Request{SessionID: "s", Workspace: root}
	w := wiring{e: New(Config{ContextPreparation: true, Getenv: getenv}), getenv: getenv, mode: &modeCell{mode: approval.ModeWorkspace}}
	state := &preparedState{known: map[string]string{}, source: w.ruleSource(req)}
	w.prepared = state
	original := core.UserInput{ID: "first", Text: "api/item.go"}
	w.prepare(t.Context(), req, state, []core.UserInput{original}, "")
	state.pending.observe(sessionstore.Item{Kind: sessionstore.ItemInput, Data: inbox.Input{Kind: inbox.InputExternal, ID: inbox.ID(original.ID)}})
	state.pending.claim()
	live := w.liveInput(req)
	clearBatch := live(t.Context(), nil, "clear")
	require.Nil(t, state.pending.waiting(), "a prepared clear is still private")
	require.NotNil(t, clearBatch.commit)
	clearBatch.commit()
	require.NotNil(t, state.pending.waiting())
	batch := live(t.Context(), &core.UserInput{ID: "next", Text: "check tests too"}, "")
	state.pending.observe(sessionstore.Item{Kind: sessionstore.ItemModelResponse})
	for _, in := range batch.commit() {
		require.False(t, strings.Contains(in.Text, "original rule"))
	}
	require.Empty(t, state.paths)
}

// The coordinator can record the answer after the live clear worker
// finishes but before the session accepts its batch. Do not revive the
// answered paths even if an earlier prepared clear was superseded.
func TestPreparedContextAnswerBeforeClearAcceptance(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(root, "api"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(root, "api", "AGENTS.md"), []byte("original rule"), 0o600))
	getenv := func(string) string { return "" }
	req := core.Request{SessionID: "s", Workspace: root}
	w := wiring{e: New(Config{ContextPreparation: true, Getenv: getenv}), getenv: getenv, mode: &modeCell{mode: approval.ModeWorkspace}}
	state := &preparedState{known: map[string]string{}, source: w.ruleSource(req)}
	w.prepared = state
	task := core.UserInput{ID: "first", Text: "api/item.go"}
	w.prepare(t.Context(), req, state, []core.UserInput{task}, "")
	state.pending.observe(sessionstore.Item{Kind: sessionstore.ItemInput, Data: inbox.Input{Kind: inbox.InputExternal, ID: inbox.ID(task.ID)}})
	state.pending.claim()
	prepare := w.liveInput(req)
	prepare(t.Context(), nil, "clear")
	batch := prepare(t.Context(), nil, "clear")
	require.Nil(t, state.pending.waiting())
	require.NotEmpty(t, state.paths)
	require.NotEmpty(t, state.directoryRules)
	state.pending.observe(sessionstore.Item{Kind: sessionstore.ItemModelResponse})
	require.Equal(t, batch.messages, batch.commit())
	require.Empty(t, state.paths)
	require.Empty(t, state.directoryRules)
	require.Nil(t, state.pending.waiting())
	for _, in := range prepare(t.Context(), &core.UserInput{ID: "next", Text: "check tests too"}, "").commit() {
		require.NotContains(t, in.Text, "original rule")
	}
}
