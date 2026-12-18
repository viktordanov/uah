package store_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/run/harness"
	"github.com/viktordanov/uah-core/run/stream"

	"github.com/viktordanov/uah/internal/store"
)

func TestPickerListsChangedRunsWhileAnotherWriterHoldsIndex(t *testing.T) {
	ctx, dir := t.Context(), t.TempDir()
	writePickerRun(t, dir, "one", "old")
	original, err := store.List(ctx, dir)
	require.NoError(t, err)
	require.Len(t, original, 1)
	db, err := sql.Open("sqlite", "file:"+filepath.Join(dir, "uah.db"))
	require.NoError(t, err)
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	_, err = tx.ExecContext(ctx, "UPDATE meta SET value = value")
	require.NoError(t, err)
	writePickerRun(t, dir, "one", "updated")
	writePickerRun(t, dir, "two", "updated")
	// The picker must find current files while the other process still holds the write lock.
	deadline, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	infos, err := store.List(deadline, dir)
	require.NoError(t, err)
	require.NoError(t, deadline.Err())
	require.Len(t, infos, 1)
	require.Equal(t, "updated", infos[0].ID)
	require.Equal(t, 2, infos[0].Runs)
	picker, err := store.Picker(deadline, dir)
	require.NoError(t, err)
	require.Equal(t, infos, picker)
	// A regular index open must still wait for the other writer. Preparing
	// an FTS statement before our first write can bypass the busy timeout.
	release := time.AfterFunc(100*time.Millisecond, func() { _ = tx.Rollback() })
	defer release.Stop()
	ix, err := store.Open(deadline, dir)
	require.NoError(t, err)
	defer ix.Close()
	next, err := ix.Sessions(ctx)
	require.NoError(t, err)
	require.Equal(t, utc(infos), utc(next))
}

func TestReconcileRollsBackFailedReplacement(t *testing.T) {
	ctx, dir := t.Context(), t.TempDir()
	writePickerRun(t, dir, "one", "old")
	ix, err := store.Open(ctx, dir)
	require.NoError(t, err)
	defer ix.Close()

	// Fail a replacement after an earlier batch has been written. The
	// run and full-text tables must roll back together.
	db, err := sql.Open("sqlite", "file:"+filepath.Join(dir, "uah.db"))
	require.NoError(t, err)
	defer db.Close()
	_, err = db.ExecContext(ctx, `CREATE TRIGGER stop_insert BEFORE INSERT ON runs WHEN NEW.run_id = 'one'
		BEGIN SELECT RAISE(ABORT, 'replacement failed'); END`)
	require.NoError(t, err)
	for i := range 130 {
		writeSearchRun(t, dir, fmt.Sprintf("early-%03d", i), "uncommitted", "")
	}
	writePickerRun(t, dir, "one", "updated")
	require.ErrorContains(t, ix.Reconcile(ctx), "replacement failed")
	var count int
	require.NoError(t, db.QueryRowContext(ctx, "SELECT count(*) FROM messages").Scan(&count))
	require.Zero(t, count)
	original, err := ix.Sessions(ctx)
	require.NoError(t, err)
	require.Len(t, original, 1)
	require.Equal(t, "old", original[0].ID)
}

func writePickerRun(t *testing.T, dir, id, session string) {
	t.Helper()
	path := filepath.Join(dir, "runs", id)
	require.NoError(t, os.MkdirAll(path, 0o700))
	raw, err := json.Marshal(stream.SummaryDTO{RunID: id, SessionID: session, Status: "ok", StartedAt: time.Unix(1, 0)})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(path, harness.SummaryFile), raw, 0o600))
}

// --last must choose the same session if a busy or unavailable index
// sends listing through the files. All runs here finish at the same time.
func TestListingTiesMatchWithoutIndex(t *testing.T) {
	dir := t.TempDir()
	for i := range 12 {
		writePickerRun(t, dir, fmt.Sprintf("run-%02d", i), fmt.Sprintf("chat-%02d", 11-i))
	}
	indexed, err := store.List(t.Context(), dir)
	require.NoError(t, err)
	require.Len(t, indexed, 12)
	require.Equal(t, "chat-00", indexed[0].ID)
	path := filepath.Join(dir, "uah.db")
	require.NoError(t, os.Rename(path, path+".saved"))
	require.NoError(t, os.Mkdir(path, 0o700))
	fallback, err := store.List(t.Context(), dir)
	require.NoError(t, err)
	require.Equal(t, utc(indexed), utc(fallback))
}
