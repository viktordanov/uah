package store_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah-core/run/harness"
	"github.com/viktordanov/uah-core/run/stream"

	"github.com/viktordanov/uah/internal/store"
)

func writeSearchRun(t *testing.T, dir, id, prompt, answer string) {
	t.Helper()
	run := filepath.Join(dir, "runs", id)
	require.NoError(t, os.MkdirAll(run, 0o700))
	data, err := json.Marshal(stream.SummaryDTO{RunID: id, SessionID: id, Status: "ok", Answer: answer})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(run, harness.SummaryFile), data, 0o600))
	data, err = json.Marshal(map[string]string{"prompt": prompt})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(run, harness.RequestFile), data, 0o600))
}

// Loading a new history must not scan the full-text table per run. A
// replacement must still remove both the old prompt and the old answer.
func TestReconcileReplacesSearchText(t *testing.T) {
	ctx, dir := t.Context(), t.TempDir()
	writeSearchRun(t, dir, "one", "oldquestion", "oldanswer")
	writeSearchRun(t, dir, "two", "differentquestion", "differentanswer")
	ix, err := store.Open(ctx, dir)
	require.NoError(t, err)
	defer ix.Close()
	check := func(term, id string) {
		t.Helper()
		found, err := ix.Search(ctx, term)
		require.NoError(t, err)
		if id == "" {
			assert.Empty(t, found, term)

			return
		}
		require.Len(t, found, 1, term)
		assert.Equal(t, id, found[0].ID)
	}
	check("oldquestion", "one")
	check("oldanswer", "one")
	writeSearchRun(t, dir, "one", "newquestion", "longer newanswer")
	require.NoError(t, ix.Reconcile(ctx))
	check("oldquestion", "")
	check("oldanswer", "")
	check("newquestion", "one")
	check("newanswer", "one")
	require.NoError(t, os.Remove(filepath.Join(dir, "runs", "one", harness.SummaryFile)))
	require.NoError(t, ix.Reconcile(ctx))
	check("newanswer", "")
	check("differentquestion", "two")
	check("differentanswer", "two")
}

// Exercise a partial write in the middle of several batches, a deleted
// run, replacements with no answer and an imported ID with punctuation.
func TestReconcileMixedChanges(t *testing.T) {
	ctx, dir := t.Context(), t.TempDir()
	ids := make([]string, 260)
	for i := range ids {
		ids[i] = fmt.Sprintf("run-'%03d", i)
		writeSearchRun(t, dir, ids[i], "oldquestion", "oldanswer")
	}
	ix, err := store.Open(ctx, dir)
	require.NoError(t, err)
	defer ix.Close()
	summary := func(i int) string { return filepath.Join(dir, "runs", ids[i], harness.SummaryFile) }
	for _, id := range ids {
		writeSearchRun(t, dir, id, "newquestion", "")
	}
	require.NoError(t, os.WriteFile(summary(130), []byte("{"), 0o600))
	require.NoError(t, os.Remove(summary(5)))
	require.NoError(t, ix.Reconcile(ctx))
	for _, term := range []string{"oldquestion", "oldanswer"} {
		found, err := ix.Search(ctx, term)
		require.NoError(t, err)
		require.Len(t, found, 1)
		require.Equal(t, ids[130], found[0].ID)
	}
	found, err := ix.Search(ctx, "newquestion")
	require.NoError(t, err)
	require.Len(t, found, len(ids)-2)
	// Retrying the partial write replaces its old text. Recreating the
	// missing run with no text must not bring its old answer back.
	writeSearchRun(t, dir, ids[130], "newquestion", "")
	writeSearchRun(t, dir, ids[5], "", "")
	require.NoError(t, ix.Reconcile(ctx))
	found, err = ix.Search(ctx, "oldanswer")
	require.NoError(t, err)
	require.Empty(t, found)
	require.NoError(t, ix.Forget(ctx, ids[:len(ids)-1]))
	found, err = ix.Search(ctx, "newquestion")
	require.NoError(t, err)
	require.Len(t, found, 1)
	require.Equal(t, ids[len(ids)-1], found[0].ID)
}

// BenchmarkRebuildIndex measures the cold open after a schema upgrade,
// using the same 2,000 run fixture as BenchmarkLoadSession.
func BenchmarkRebuildIndex(b *testing.B) {
	dir := manyRuns(b, 200, 10)
	for b.Loop() {
		ix, err := store.Open(b.Context(), dir)
		require.NoError(b, err)
		require.NoError(b, ix.Close())
		b.StopTimer()
		require.NoError(b, os.Remove(filepath.Join(dir, "uah.db")))
		b.StartTimer()
	}
}

// BenchmarkReconcileChanges restamps a subset of 2,000 indexed summaries.
// Keep the filesystem edits outside the measured open and close.
func BenchmarkReconcileChanges(b *testing.B) {
	dir := manyRuns(b, 200, 10)
	ix, err := store.Open(b.Context(), dir)
	require.NoError(b, err)
	require.NoError(b, ix.Close())
	stamp := time.Unix(1, 0)
	for _, n := range []int{0, 1, 100} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			for b.Loop() {
				b.StopTimer()
				stamp = stamp.Add(time.Second)
				for i := range n {
					path := filepath.Join(dir, "runs", fmt.Sprintf("run-%06d", i), harness.SummaryFile)
					require.NoError(b, os.Chtimes(path, stamp, stamp))
				}
				b.StartTimer()
				ix, err := store.Open(b.Context(), dir)
				require.NoError(b, err)
				require.NoError(b, ix.Close())
			}
		})
	}
}
