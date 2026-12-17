package embedded

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/harness/inbox"
	"github.com/viktordanov/uah-core/harness/sessionstore"
	"github.com/viktordanov/uah-core/run/core"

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
	assert.NotEmpty(t, state.known[contextprep.DirectoryPrefix+filepath.Join(state.source.Workspace, "api")])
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

// After a live clear, two steers may check the same pending input while
// the canceled worker winds down. Only an accepted worker owns its result.
func TestPreparedWithdrawDeferredPaths(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"alias", "case"} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			alias := filepath.Join(t.TempDir(), "project")
			require.NoError(t, os.Symlink(root, alias))
			require.NoError(t, os.Mkdir(filepath.Join(root, "docs"), 0o700))
			require.NoError(t, os.Mkdir(filepath.Join(root, "api"), 0o700))
			require.NoError(t, os.WriteFile(filepath.Join(root, "api", "AGENTS.md"), []byte("deferred instructions"), 0o600))
			original := filepath.Join(alias, "api", "one.go")
			if name == "case" {
				if _, err := os.Stat(filepath.Join(root, "API")); os.IsNotExist(err) {
					t.Skip("case-sensitive filesystem")
				}
				original = "API/one.go"
			}
			req := core.Request{Workspace: alias}
			w := wiring{e: New(Config{ContextPreparation: true})}
			s := &preparedState{opened: true, known: map[string]string{}, source: w.ruleSource(req)}
			s.pending.add("first", []string{original})
			s.pending.claim()
			_, _, held := s.pending.paths(nil)
			require.NotNil(t, held)
			s.acceptClear(s.liveDraft(), permissionState{}, nil, held)
			input := []core.UserInput{{ID: "next", Text: "read docs/two.go"}}
			withdrawn, active := s.liveDraft(), s.liveDraft()
			worker := make(chan *deferredSteer, 1)
			go func() { worker <- withdrawn.afterClear(nil, input) }()
			next := active.afterClear(nil, input)
			require.NotNil(t, <-worker)
			require.NotNil(t, next)
			assert.Empty(t, s.paths)
			assert.Equal(t, []string{original}, held.paths)
			got := s.acceptSteer(permissionState{}, nil, input, next)
			require.Contains(t, fmt.Sprint(got), "deferred instructions")
			want := []string{"docs/two.go", "api/one.go"}
			assert.Equal(t, want, s.paths)
			pending, _, _ := s.pending.paths(nil)
			assert.Equal(t, want, pending, "a second clear must use the accepted spellings")
			assert.Equal(t, []string{original}, held.paths, "late workers still read the old snapshot")
		})
	}
}

// The retained prefix can end partway through an older task. A later
// clear must see the right spelling for each input, even at that edge.
func TestPreparedDeferredPathWindow(t *testing.T) {
	t.Parallel()
	var pending pendingScopes
	older := []string{"old/a", "old/b", "old/c"}
	newer := make([]string, 127)
	for i := range newer {
		newer[i] = fmt.Sprintf("path/%d", i)
	}
	pending.add("older", older)
	pending.add("newer", newer)
	for _, id := range []inbox.ID{"older", "newer"} {
		pending.observe(sessionstore.Item{Kind: sessionstore.ItemInput, Data: inbox.Input{Kind: inbox.InputExternal, ID: id}})
	}
	pending.claim()
	_, _, held := pending.paths(nil)
	require.NotNil(t, held)
	require.Len(t, held.paths, 128)
	pending.deferred = held
	refreshed := slices.Clone(held.paths)
	refreshed[0], refreshed[127] = "Path/0", "Old/a"
	retry := &deferredSteer{task: held, retained: refreshed}
	require.True(t, pending.acceptDeferred(retry))
	assert.Equal(t, "Path/0", newer[0])
	assert.Equal(t, []string{"Old/a", "old/b", "old/c"}, older)
	assert.Equal(t, "old/a", held.paths[127])
	// A completed response retires the snapshot.
	pending.observe(sessionstore.Item{Kind: sessionstore.ItemModelResponse})
	refreshed[127] = "stale"
	assert.False(t, pending.acceptDeferred(retry))
	assert.Equal(t, "Old/a", older[0])
}
