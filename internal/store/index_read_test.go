package store_test

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/run/harness"
	"github.com/viktordanov/uah-core/run/stream"

	"github.com/viktordanov/uah/internal/store"
)

// Existing v3 databases get the narrow index in place. The run files remain
// authoritative even when a write changes neither directory timestamp.
func TestStampIndexUpgradeAndRewrite(t *testing.T) {
	ctx, dir := t.Context(), t.TempDir()
	writeSearchRun(t, dir, "one", "needle", "oldanswer")
	ix, err := store.Open(ctx, dir)
	require.NoError(t, err)
	require.NoError(t, ix.Close())
	db, err := sql.Open("sqlite", filepath.Join(dir, "uah.db"))
	require.NoError(t, err)
	defer db.Close()
	_, err = db.ExecContext(ctx, "DROP INDEX IF EXISTS runs_by_stamp; INSERT INTO meta VALUES ('witness','present')")
	require.NoError(t, err)

	runs := filepath.Join(dir, "runs")
	run := filepath.Join(runs, "one")
	stamp := func(path string) time.Time {
		t.Helper()
		fi, err := os.Stat(path)
		require.NoError(t, err)

		return fi.ModTime()
	}
	rootStamp, runStamp := stamp(runs), stamp(run)
	writeSearchRun(t, dir, "one", "needle", "newanswer")
	later := time.Unix(123456789, 123)
	require.NoError(t, os.Chtimes(filepath.Join(run, harness.SummaryFile), later, later))
	require.NoError(t, os.Chtimes(run, runStamp, runStamp))
	require.NoError(t, os.Chtimes(runs, rootStamp, rootStamp))

	ix, err = store.Open(ctx, dir)
	require.NoError(t, err)
	defer ix.Close()
	found, err := ix.Search(ctx, "newanswer")
	require.NoError(t, err)
	require.Len(t, found, 1)
	stale, err := ix.Search(ctx, "oldanswer")
	require.NoError(t, err)
	require.Empty(t, stale)
	var witness string
	require.NoError(t, db.QueryRowContext(ctx, "SELECT value FROM meta WHERE key='witness'").Scan(&witness))
	require.Equal(t, "present", witness)
	var indexed int
	require.NoError(t, db.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema WHERE name='runs_by_stamp' AND type='index'").Scan(&indexed))
	require.Equal(t, 1, indexed)
}

// The old descending fold used the last row among the earliest starts for
// the prompt and the first row among the latest starts for the settings.
func TestSessionListingTiedStarts(t *testing.T) {
	ctx, dir := t.Context(), t.TempDir()
	for i, second := range []int64{20, 10, 20, 10} {
		id := fmt.Sprintf("run-%d", i)
		writeSearchRun(t, dir, id, id+" needle", "")
		summary := stream.SummaryDTO{
			RunID: id, SessionID: "mixed", Model: id, Status: "ok",
			StartedAt: time.Unix(second, 0), WallMS: int64((i + 1) * 10000),
			Stats: stream.StatsDTO{Tokens: stream.TokensDTO{Input: int64(i + 1)}},
		}
		raw, err := json.Marshal(summary)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(dir, "runs", id, harness.SummaryFile), raw, 0600))
	}
	all, err := store.List(ctx, dir)
	require.NoError(t, err)
	require.Len(t, all, 1)
	info := all[0]
	require.Equal(t, "run-0", info.Model)
	require.Equal(t, "run-3 needle", info.FirstPrompt)
	require.Equal(t, 4, info.Runs)
	require.Equal(t, int64(10), info.Tokens.InputTokens)
	require.Equal(t, int64(10), info.Started.Unix())
	require.Equal(t, int64(50), info.LastActivity.Unix())
	prefix, err := store.ListPrefix(ctx, dir, "mix")
	require.NoError(t, err)
	require.Equal(t, all, prefix)
	search, err := store.SearchIn(ctx, dir, "needle")
	require.NoError(t, err)
	require.Equal(t, all, search)
}

// BenchmarkLongPrompts separates looking for changed summaries from
// reading the prompts and folding runs into session rows.
func BenchmarkLongPrompts(b *testing.B) {
	dir := manyRuns(b, 200, 10)
	data, err := json.Marshal(map[string]string{"prompt": strings.Repeat("long prompt ", 768)})
	require.NoError(b, err)
	for i := range 2000 {
		path := filepath.Join(dir, "runs", fmt.Sprintf("run-%06d", i), harness.RequestFile)
		require.NoError(b, os.WriteFile(path, data, 0o600))
	}
	ix, err := store.Open(b.Context(), dir)
	require.NoError(b, err)
	defer ix.Close()
	b.Run("reconcile", func(b *testing.B) {
		for b.Loop() {
			require.NoError(b, ix.Reconcile(b.Context()))
		}
	})
	b.Run("sessions", func(b *testing.B) {
		for b.Loop() {
			infos, err := ix.Sessions(b.Context())
			require.NoError(b, err)
			require.Len(b, infos, 200)
			require.Len(b, infos[0].FirstPrompt, 12*768)
		}
	})
}
