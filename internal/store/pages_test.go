package store_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah-core/run/core"
	"github.com/viktordanov/uah-core/run/harness"
	"github.com/viktordanov/uah-core/run/stream"

	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/session"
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
	assert.Equal(t, all[0].Record.Result.Stats.Tokens.Add(all[1].Record.Result.Stats.Tokens), latest.OlderStats.Tokens)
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
			summary.Stats.ToolCalls, summary.Stats.MaxParallelTools = int(n), int(n)
			summary.Stats.ToolBusyMS = n * 10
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
	assert.Equal(t, session.RunStats{Tokens: core.Tokens{InputTokens: 10, OutputTokens: 1}, ToolCalls: 1, MaxParallel: 1, ToolBusy: 10 * time.Millisecond}, page.OlderStats)

	first, err := page.Older.Previous(ctx, 2)
	require.NoError(t, err)
	require.Len(t, first.Runs, 2)
	assert.Equal(t, "a", first.Runs[0].Record.Result.Request.RunID)
	assert.False(t, first.Runs[1].Record.Complete)
	assert.Nil(t, first.Older)

	full, err := store.Recent(ctx, state, loaded, 4)
	require.NoError(t, err)
	assert.Nil(t, full.Older)
	assert.Zero(t, full.OlderStats)
	assert.Equal(t, append(first.Runs, page.Runs...), full.Runs)
}

func TestRecentSummaryStatsRebuildAndFileFallback(t *testing.T) {
	for _, path := range []string{"version 2", "unavailable index"} {
		t.Run(path, func(t *testing.T) {
			root := t.TempDir()
			ctx := t.Context()
			files := map[string][]byte{}
			for i, id := range []string{"first", "last"} {
				dir := filepath.Join(root, "runs", id)
				require.NoError(t, os.MkdirAll(dir, 0o700))
				dto := stream.SummaryDTO{
					RunID: id, SessionID: loaded, StartedAt: time.Unix(int64(i), 0), Status: string(core.StatusOK),
					Stats: stream.StatsDTO{
						Turns: 4, ToolCalls: 6, MaxParallelTools: 3, ToolModelOverlapMS: 87, ToolBusyMS: 240,
						Tokens: stream.TokensDTO{Input: 17, Output: 5},
					},
				}
				data, err := json.Marshal(dto)
				require.NoError(t, err)
				files[filepath.Join(dir, harness.SummaryFile)] = data
				files[filepath.Join(dir, harness.EventsFile)] = []byte{}
			}
			for name, data := range files {
				require.NoError(t, os.WriteFile(name, data, 0o600))
			}
			index := filepath.Join(root, "uah.db")
			if path == "version 2" {
				db, err := sql.Open("sqlite", index)
				require.NoError(t, err)
				_, err = db.ExecContext(ctx, "CREATE TABLE meta(key TEXT PRIMARY KEY, value TEXT NOT NULL); INSERT INTO meta VALUES('schema','2'); CREATE TABLE runs(run_id TEXT PRIMARY KEY, tokens TEXT NOT NULL)")
				require.NoError(t, err)
				require.NoError(t, db.Close())
			} else {
				require.NoError(t, os.Mkdir(index, 0o700))
			}
			stats := session.RunStats{Turns: 4, ToolCalls: 6, MaxParallel: 3, Overlap: 87 * time.Millisecond, ToolBusy: 240 * time.Millisecond, Tokens: core.Tokens{InputTokens: 17, OutputTokens: 5}}
			page, err := store.Recent(ctx, root, loaded, 1)
			require.NoError(t, err)
			if path == "version 2" {
				require.Equal(t, 1, page.Older.Len())
				assert.Equal(t, stats, page.OlderStats)
				db, err := sql.Open("sqlite", index)
				require.NoError(t, err)
				defer db.Close()
				var version string
				require.NoError(t, db.QueryRowContext(ctx, "SELECT value FROM meta WHERE key='schema'").Scan(&version))
				assert.Equal(t, "3", version)
				// The witness would disappear if opening the same index rebuilt it again.
				_, err = db.ExecContext(ctx, "INSERT INTO meta VALUES('witness','survived')")
				require.NoError(t, err)
				again, err := store.Recent(ctx, root, loaded, 1)
				require.NoError(t, err)
				assert.Equal(t, stats, again.OlderStats)
				var witness string
				require.NoError(t, db.QueryRowContext(ctx, "SELECT value FROM meta WHERE key='witness'").Scan(&witness))
				assert.Equal(t, "survived", witness)
			} else {
				require.Nil(t, page.Older)
				require.Len(t, page.Runs, 2)
				assert.Zero(t, page.OlderStats)
			}
			for _, run := range page.Runs {
				var got session.RunStats
				got.Add(run.Record.Result.Stats)
				assert.Equal(t, stats, got)
			}
			for name, data := range files {
				got, err := os.ReadFile(name)
				require.NoError(t, err)
				assert.Equal(t, data, got)
			}
		})
	}
}
