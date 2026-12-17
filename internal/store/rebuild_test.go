package store_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah-core/run/harness"
	"github.com/viktordanov/uah-core/run/stream"

	"github.com/viktordanov/uah/internal/store"
)

// Loading a new history must not scan the full-text table per run. A
// replacement must still remove both the old prompt and the old answer.
func TestReconcileReplacesSearchText(t *testing.T) {
	ctx, dir := t.Context(), t.TempDir()
	write := func(id, prompt, answer string) {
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
	write("one", "oldquestion", "oldanswer")
	write("two", "differentquestion", "differentanswer")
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
	write("one", "newquestion", "longer newanswer")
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
