package store_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uagent/core"
	"github.com/viktordanov/uagent/harness"
	"github.com/viktordanov/uagent/stream"

	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/store"
	"github.com/viktordanov/uah/testing/harnesstest"
)

func TestRecentReadsRunEventsOnlyWhenRequested(t *testing.T) {
	env := harnesstest.NewEnv(t)
	runs(t, env, loaded, "first", "second", "third", "last")
	ctx := t.Context()
	all, err := store.Load(ctx, env.StateDir, loaded)
	require.NoError(t, err)
	require.Len(t, all, 4)
	dir := filepath.Join(env.StateDir, "sessions")
	log := compaction.OpenLog(dir, loaded)
	for _, at := range []time.Time{all[0].Record.Result.StartedAt.Add(-time.Hour), all[1].Record.Result.StartedAt, all[2].Record.Result.StartedAt, all[3].Record.Result.StartedAt.Add(time.Minute)} {
		require.NoError(t, log.Append(compaction.Record{At: at, Covered: 1, Hash: "test", Summary: "saved"}))
	}
	all, err = store.Load(ctx, env.StateDir, loaded)
	require.NoError(t, err)
	first := filepath.Join(all[0].Record.Dir, harness.EventsFile)
	require.NoError(t, os.Rename(first, first+".away"))

	latest, err := store.Recent(ctx, env.StateDir, loaded, 2)
	require.NoError(t, err, "a missing older events file must not block opening")
	require.Equal(t, all[2:], latest.Runs)
	require.Equal(t, 2, latest.Older.Len())
	assert.Equal(t, all[0].Record.Result.Stats.Tokens.Add(all[1].Record.Result.Stats.Tokens), latest.OlderTokens)
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	_, err = latest.Older.Previous(cancelled, 1)
	require.ErrorIs(t, err, context.Canceled)

	// Later runs or records must not shift a running TUI's cursor.
	runs(t, env, loaded, "appended after resume")
	require.NoError(t, log.Append(compaction.Record{At: all[1].Record.Result.StartedAt, Covered: 2, Hash: "later"}))
	middle, err := latest.Older.Previous(ctx, 1)
	require.NoError(t, err)
	require.Equal(t, all[1:2], middle.Runs)
	require.Equal(t, 1, middle.Older.Len())
	_, err = middle.Older.Previous(ctx, 1)
	require.ErrorIs(t, err, os.ErrNotExist)
	require.NoError(t, os.Rename(first+".away", first))
	oldest, err := middle.Older.Previous(ctx, 1)
	require.NoError(t, err)
	require.Nil(t, oldest.Older)
	assert.Equal(t, all[:1], oldest.Runs)
	rest, err := latest.Older.Previous(ctx, 0)
	require.NoError(t, err)
	assert.Equal(t, all[:2], rest.Runs)
}

func TestRecentReplaysSavedRewindsAcrossPageBoundaries(t *testing.T) {
	env := harnesstest.NewEnv(t)
	runs(t, env, loaded, "before the cut", "after the cut")
	dir := filepath.Join(env.StateDir, "sessions")
	require.NoError(t, compaction.OpenRewinds(dir, loaded).Append(compaction.Rewind{At: time.Now(), MessageID: "earlier", From: 1, To: 3}))
	all, err := store.Load(t.Context(), env.StateDir, loaded)
	require.NoError(t, err)
	page, err := store.Recent(t.Context(), env.StateDir, loaded, 1)
	require.NoError(t, err)
	require.Len(t, page.Runs, 2)
	assert.Nil(t, page.Older)
	assert.Equal(t, all, page.Runs)
}

// The newest four summaries are being rewritten. The cursor skips two
// entire pages to read c and d. Only a and b are left, and b is running.
func TestRecentCountsOnlyRunsStillDeferredAfterUnreadablePages(t *testing.T) {
	state := t.TempDir()
	ctx := t.Context()
	started := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	// Insert tied runs in a different order than their run IDs.
	for _, group := range [][]string{{"c", "d", "e", "f", "g", "h"}, {"a", "b"}} {
		for _, id := range group {
			dir := filepath.Join(state, "runs", id)
			require.NoError(t, os.MkdirAll(dir, 0o700))
			summary := stream.SummaryDTO{RunID: id, SessionID: loaded, StartedAt: started, Status: string(core.StatusOK)}
			if id == "b" {
				summary.Status = string(core.StatusRunning)
			}
			n := int64(id[0] - 'a' + 1)
			summary.Stats.Tokens = stream.TokensDTO{Input: 10 * n, Output: n}
			data, err := json.Marshal(summary)
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(filepath.Join(dir, harness.SummaryFile), data, 0o600))
			require.NoError(t, os.WriteFile(filepath.Join(dir, harness.EventsFile), nil, 0o600))
		}
		ix, err := store.Open(ctx, state)
		require.NoError(t, err)
		require.NoError(t, ix.Close())
	}
	// A partial summary keeps its last known row when the index reopens.
	for _, id := range []string{"e", "f", "g", "h"} {
		require.NoError(t, os.WriteFile(filepath.Join(state, "runs", id, harness.SummaryFile), []byte("{"), 0o600))
	}
	page, err := store.Recent(ctx, state, loaded, 2)
	require.NoError(t, err)
	require.Len(t, page.Runs, 2)
	assert.Equal(t, "c", page.Runs[0].Record.Result.Request.RunID)
	assert.Equal(t, "d", page.Runs[1].Record.Result.Request.RunID)
	require.Equal(t, 2, page.Older.Len())
	assert.Equal(t, core.Tokens{InputTokens: 10, OutputTokens: 1}, page.OlderTokens)

	first, err := page.Older.Previous(ctx, 2)
	require.NoError(t, err)
	require.Len(t, first.Runs, 2)
	assert.Equal(t, "a", first.Runs[0].Record.Result.Request.RunID)
	assert.False(t, first.Runs[1].Record.Complete)
	assert.Nil(t, first.Older)

	full, err := store.Recent(ctx, state, loaded, 4)
	require.NoError(t, err)
	assert.Nil(t, full.Older)
	assert.Zero(t, full.OlderTokens)
	assert.Equal(t, append(first.Runs, page.Runs...), full.Runs)
}
