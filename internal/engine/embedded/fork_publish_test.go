package embedded

import (
	"encoding/json/jsontext"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah-core/harness/inbox"
	"github.com/viktordanov/uah-core/harness/sessionstore"
	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/compaction"
	uahsession "github.com/viktordanov/uah/internal/session"
)

func TestCheckpointForkLateRecordFailure(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	// The first item exceeds the staging buffer and reaches the file.
	// An invalid final payload must still leave no visible child.
	history := forkHistory{items: []sessionstore.Item{
		{Kind: sessionstore.ItemInput, Data: inbox.Input{Kind: inbox.InputExternal, Payload: jsontext.Value(`"` + strings.Repeat("x", 128<<10) + `"`)}},
		{Kind: sessionstore.ItemInput, Data: inbox.Input{Kind: inbox.InputExternal, Payload: jsontext.Value("{")}},
	}}
	require.ErrorContains(t, createFork(t.Context(), history, dir, "parent", "child"), "copy the parent's history")
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Empty(t, entries)
}

func TestCheckpointForkSummaryWriteFailure(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	history := forkHistory{records: []compaction.Record{{Covered: 1, Hash: "hash", Remote: jsontext.Value("{")}}}
	err := createFork(t.Context(), history, dir, "parent", "child")
	require.ErrorContains(t, err, "failed to encode the compaction")
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Empty(t, entries, "discard the private session when the new summary cannot be written")
}

func TestCheckpointForkPartialPublication(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	stage := t.TempDir()
	put := func(dir, name, body string) {
		t.Helper()
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600))
	}
	put(stage, "child.compaction.jsonl", "summary")
	put(stage, "child.forktmp", "temporary path")
	put(stage, "child.session.jsonl", "session")
	put(dir, "child.forktmp", "pre-existing")
	require.ErrorIs(t, publishFork(stage, dir, "child"), fs.ErrExist)
	require.NoFileExists(t, filepath.Join(dir, "child.session.jsonl"))
	require.NoFileExists(t, filepath.Join(dir, "child.compaction.jsonl"), "remove the already published sidecar")
	got, err := os.ReadFile(filepath.Join(dir, "child.forktmp"))
	require.NoError(t, err)
	require.Equal(t, "pre-existing", string(got))
	// A different file in the same slot no longer belongs to this fork.
	put(dir, "child.compaction.jsonl", "replacement")
	require.NoError(t, rollbackFork(stage, dir, []string{"child.compaction.jsonl"}))
	got, err = os.ReadFile(filepath.Join(dir, "child.compaction.jsonl"))
	require.NoError(t, err)
	require.Equal(t, "replacement", string(got))
}

func TestCheckpointForkSyncFailure(t *testing.T) {
	t.Parallel()
	// A pipe accepts the bytes but cannot sync them. A successful write
	// alone must not grant permission to publish the child.
	reader, writer, err := os.Pipe()
	require.NoError(t, err)
	defer reader.Close()
	err = writeSyncClose(writer, []byte("metadata"))
	require.ErrorContains(t, err, "sync")
	_, err = writer.Stat()
	require.ErrorIs(t, err, os.ErrClosed)
	data, err := io.ReadAll(reader)
	require.NoError(t, err)
	require.Equal(t, "metadata", string(data))
}

func TestCheckpointForkAuxiliaryMetadata(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	const parent, child = "parent", "child"
	temp := uahsession.TempDir(dir, parent)
	in, err := messageInput(core.UserInput{ID: "tmpdir", Role: core.RoleDeveloper, Text: "Use " + temp})
	require.NoError(t, err)
	history := forkHistory{
		items:   []sessionstore.Item{{Kind: sessionstore.ItemInput, Data: in}},
		records: []compaction.Record{{Covered: 1, Hash: "hash", Summary: "preserve this"}},
	}
	effort := []byte(`{"error":"rejected"}`)
	require.NoError(t, os.WriteFile(effortUpdatesPath(dir, parent), effort, 0o600))
	searchPath := searchLogPath(dir, parent)
	// Fail after the private session, summary and effort file were saved.
	require.NoError(t, os.Mkdir(searchPath, 0o700))
	require.ErrorContains(t, createFork(t.Context(), history, dir, parent, child), "web search log")
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Len(t, entries, 2, "only the parent's files survive")
	require.DirExists(t, searchPath)
	require.FileExists(t, effortUpdatesPath(dir, parent))
	require.NoError(t, os.Remove(searchPath))
	searches, err := openSearchLog(dir, parent)
	require.NoError(t, err)
	require.NoError(t, searches.add([]searchRecord{{Before: "anchor", Item: []byte(`{"type":"web_search_call"}`)}}))
	require.NoError(t, createFork(t.Context(), history, dir, parent, child))
	read := func(path string) []byte {
		t.Helper()
		data, err := os.ReadFile(path)
		require.NoError(t, err)
		return data
	}
	require.Equal(t, effort, read(effortUpdatesPath(dir, child)))
	require.Equal(t, read(searchPath), read(searchLogPath(dir, child)))
	require.Equal(t, temp, string(read(forkTempPath(dir, child))))
	require.FileExists(t, compaction.OpenLog(dir, child).Path())
	require.FileExists(t, filepath.Join(dir, child+".session.jsonl"))
}

func TestCheckpointForkRollback(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"published", "already gone", "missing proof", "replacement", "unlink denied"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			stage := interruptedFork(t, dir, "child", ".compaction.jsonl", ".forktmp", ".session.jsonl")
			const log = "child.session.jsonl"
			path := filepath.Join(dir, log)
			switch mode {
			case "already gone":
				require.NoError(t, os.Remove(path))
			case "missing proof":
				require.NoError(t, os.Remove(filepath.Join(stage, log)))
			case "replacement":
				require.NoError(t, os.Remove(path))
				require.NoError(t, os.WriteFile(path, []byte("other session"), 0o600))
			case "unlink denied":
				if os.Geteuid() == 0 {
					t.Skip("root bypasses directory write permissions")
				}
				require.NoError(t, os.Chmod(dir, 0o500))
			}
			err := rollbackFork(stage, dir, []string{"child.compaction.jsonl", "child.forktmp", log})
			if mode == "unlink denied" {
				require.NoError(t, os.Chmod(dir, 0o700))
				require.ErrorIs(t, err, fs.ErrPermission)
				require.NotContains(t, err.Error(), "child.compaction.jsonl", "stop at the session")
			}
			// Run the same recovery used when the publisher returns.
			slot, openErr := os.Open(stage)
			require.NoError(t, openErr)
			defer slot.Close()
			require.NoError(t, recoverFork(slot, dir))
			summary := compaction.OpenLog(dir, "child")
			if mode == "published" || mode == "already gone" {
				require.NoError(t, err)
				require.NoFileExists(t, path)
				require.NoFileExists(t, summary.Path())
				require.NoFileExists(t, filepath.Join(dir, "child.forktmp"))
				return
			}
			require.FileExists(t, path)
			require.FileExists(t, filepath.Join(dir, "child.forktmp"))
			records, _, readErr := summary.Records()
			require.NoError(t, readErr)
			require.Len(t, records, 1)
			require.Equal(t, "old", records[0].Summary)
			require.Error(t, err)
		})
	}
}
