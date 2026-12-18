// These tests drive session.PickerFromRuns (internal/session/pickercache.go)
// through the run index, as the TUI does. Unit tests for the cache itself
// are in internal/session/pickercache_internal_test.go.
package store_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/codereview"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/internal/store"
)

func TestPickerCacheTracksVisibility(t *testing.T) {
	ctx, dir := t.Context(), t.TempDir()
	sessions := filepath.Join(dir, "sessions")
	require.NoError(t, os.MkdirAll(sessions, 0o700))
	write := func(id string, sc session.Sidecar) string {
		t.Helper()
		data, err := json.Marshal(sc)
		require.NoError(t, err)
		path := filepath.Join(sessions, id+".uah.json")
		require.NoError(t, os.WriteFile(path, data, 0o600))

		return path
	}
	for i := range 130 {
		write(fmt.Sprint(i), session.Sidecar{Source: session.SourceTUI})
	}
	writePickerRun(t, dir, "first", "script")
	writePickerRun(t, dir, "second", "chat")
	writePickerRun(t, dir, "third", "child")
	script := write("script", session.Sidecar{Source: session.SourceRun})
	child := write("child", session.Sidecar{Source: session.SourceSubagent, Parent: "chat"})
	write("chat", session.Sidecar{Source: session.SourceTUI, Settings: &session.Saved{Model: "current"}})
	handoff := codereview.ExitMessage(codereview.Output{OverallExplanation: "private findings"}, false)
	write("legacy", session.Sidecar{Source: session.SourceRun, Held: []string{handoff}})
	check := func(want ...string) {
		t.Helper()
		direct, err := store.List(ctx, dir)
		require.NoError(t, err)
		wantRows, err := session.PickerSessions(dir, direct)
		require.NoError(t, err)
		got, err := store.Picker(ctx, dir)
		require.NoError(t, err)
		require.Equal(t, wantRows, got)
		var ids []string
		for _, in := range got {
			ids = append(ids, in.ID)
		}
		require.ElementsMatch(t, want, ids)
	}
	path := filepath.Join(dir, "cache", "picker-v1")
	check("chat", "legacy")
	first, err := os.Stat(path)
	require.NoError(t, err)
	require.Positive(t, first.Size())
	require.Equal(t, os.FileMode(0o600), first.Mode().Perm())
	check("chat", "legacy")
	next, err := os.Stat(path)
	require.NoError(t, err)
	require.True(t, os.SameFile(first, next), "an unchanged list must not republish the cache")

	// A script can become a chat with exactly the same file size and mtime.
	before, err := os.Stat(script)
	require.NoError(t, err)
	write("script", session.Sidecar{Source: session.SourceTUI})
	require.NoError(t, os.Chtimes(script, before.ModTime(), before.ModTime()))
	check("chat", "legacy", "script")
	require.NoError(t, os.Remove(child))
	writePickerRun(t, dir, "fourth", "0")
	write("1", session.Sidecar{Source: session.SourceReview, Held: []string{"private findings"}, FirstPrompt: "target"})
	data, err := os.ReadFile("../sessionfile/testdata/recorded.session.jsonl")
	require.NoError(t, err)
	transcript := filepath.Join(sessions, "2.session.jsonl")
	require.NoError(t, os.WriteFile(transcript, data, 0o600))
	check("chat", "legacy", "script", "child", "0", "1", "2")
	require.NoError(t, os.Remove(transcript))
	write("chat", session.Sidecar{Source: session.SourceRun})
	check("legacy", "script", "child", "0", "1")
	require.NoError(t, os.Remove(path))
	check("legacy", "script", "child", "0", "1")
	require.NoError(t, os.WriteFile(path, []byte("truncated"), 0o600))
	check("legacy", "script", "child", "0", "1")
}

func TestPickerCacheConcurrentFirstOpen(t *testing.T) {
	ctx, dir := t.Context(), t.TempDir()
	writePickerLibrary(t, dir)
	want, err := store.List(ctx, dir)
	require.NoError(t, err)
	var wg sync.WaitGroup
	type result struct {
		infos []session.Info
		err   error
	}
	var replies [4]result
	for i := range replies {
		wg.Go(func() { replies[i].infos, replies[i].err = store.Picker(ctx, dir) })
	}
	wg.Wait()
	for _, r := range replies {
		require.NoError(t, r.err)
		require.Equal(t, want, r.infos)
	}
	entries, err := os.ReadDir(filepath.Join(dir, "cache"))
	require.NoError(t, err)
	require.Len(t, entries, 1)
}

func TestPickerWithoutWritableCache(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	require.NoError(t, os.Symlink(outside, filepath.Join(dir, "cache")))
	writePickerLibrary(t, dir)
	for _, fallback := range []bool{false, true} {
		if fallback {
			require.NoError(t, os.Remove(filepath.Join(dir, "uah.db")))
			require.NoError(t, os.Mkdir(filepath.Join(dir, "uah.db"), 0o700))
		}
		rows, err := store.Picker(t.Context(), dir)
		require.NoError(t, err)
		require.Len(t, rows, 1)
		require.Equal(t, "visible", rows[0].ID)
	}
	entries, err := os.ReadDir(outside)
	require.NoError(t, err)
	require.Empty(t, entries)
}

func writePickerLibrary(t *testing.T, dir string) {
	t.Helper()
	sessions := filepath.Join(dir, "sessions")
	require.NoError(t, os.MkdirAll(sessions, 0o700))
	for i := range 160 {
		require.NoError(t, os.WriteFile(filepath.Join(sessions, fmt.Sprint(i)+".uah.json"), []byte(`{"source":"tui"}`), 0o600))
	}
	writePickerRun(t, dir, "first", "visible")
}
