package embedded

import (
	"bytes"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/harness/coordinator"
	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah-core/harness/sessionstore/localfile"

	"github.com/viktordanov/uah/internal/compaction"
)

func TestCheckpointOpenDesktopCall(t *testing.T) {
	t.Parallel()

	call := llm.ToolCall{CallID: "id", Name: "computer_use"}
	input := []llm.Item{{Type: llm.ItemMessage, Data: llm.Message{Role: llm.RoleSystem, Text: "sys"}}, {Type: llm.ItemToolCall, Data: call}}
	rec, err := compaction.NewRecord(input, "summary", compaction.TriggerManual, "model", time.Now())
	require.NoError(t, err)
	seed := coordinator.Recovery{Input: input[1:], Calls: []coordinator.OpenCall{{Call: call}}}
	_, err = prepareResume(&seed, rec, nil)
	require.ErrorIs(t, err, compaction.ErrMismatch, "full replay must preserve the open desktop call's turn")
	seed.Calls[0].Call.Name = "Bash"
	require.True(t, openTool(&seed, "Bash"), "a pending foreground command can still use the desktop")
}

func BenchmarkCheckpointMissingPrefix(b *testing.B) {
	dir := b.TempDir()
	log := compaction.OpenLog(dir, "test")
	require.NoError(b, log.Append(compaction.Record{Covered: 1, Hash: "hash", Shape: "shape", Summary: "valid"}))
	line, err := os.ReadFile(log.Path())
	require.NoError(b, err)
	require.NoError(b, os.WriteFile(log.Path(), bytes.Repeat(line, 4096), 0o600))
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if readPrefix(b.Context(), dir, "test") != nil {
			b.Fatal("unexpected checkpoint")
		}
	}
}

func TestCheckpointLatestDesktopSummary(t *testing.T) {
	t.Parallel()

	log := compaction.OpenLog(t.TempDir(), "test")
	rec := compaction.Record{Covered: 1, Hash: "hash", Shape: "shape", Summary: "valid"}
	require.NoError(t, log.Append(rec))
	rec.ClearedResults = []string{"pending"}
	require.NoError(t, log.Append(rec))
	snapshot, err := log.Snapshot(maxSummaryBytes)
	require.NoError(t, err)
	require.False(t, canProjectSummary(append(snapshot, '\n', ' ', '\n'), false))
	rec.ClearedResults = nil
	require.NoError(t, log.Append(rec))
	snapshot, err = log.Snapshot(maxSummaryBytes)
	require.NoError(t, err)
	require.True(t, canProjectSummary(snapshot, false))
	require.False(t, canProjectSummary(append(snapshot, []byte("bad\n")...), false))
	require.False(t, canProjectSummary(nil, false))
}

func TestCheckpointForkSummaryEligibility(t *testing.T) {
	t.Parallel()

	log := compaction.OpenLog(t.TempDir(), "test")
	for _, tc := range []struct {
		record compaction.Record
		fork   bool
	}{
		{compaction.Record{Remote: []byte(`{"type":"compaction"}`)}, false},
		{compaction.Record{Ledger: "retained facts"}, false},
		{compaction.Record{Floor: 1}, false},
		{compaction.Record{Summary: "local summary"}, true},
	} {
		r := tc.record
		r.Covered, r.Hash, r.Shape = 1, "hash", "shape"
		require.NoError(t, log.Append(r))
		snapshot, err := log.Snapshot(maxSummaryBytes)
		require.NoError(t, err)
		require.True(t, canProjectSummary(snapshot, false))
		require.Equal(t, tc.fork, canProjectSummary(snapshot, true))
	}
}

func TestCheckpointSummarySnapshot(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	const id = "test"
	log := compaction.OpenLog(dir, id)
	rec := compaction.Record{Covered: 1, Hash: "hash", Shape: "shape", Summary: "valid"}
	require.NoError(t, log.Append(rec))
	key := summaryKey(dir, id)
	require.NotEmpty(t, key)
	records, _, err := summaryRecords(dir, id, key)
	require.NoError(t, err)
	require.Equal(t, []compaction.Record{rec}, records)
	// A valid record after a bad line is useful for canonical replay only.
	original, err := os.ReadFile(log.Path())
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(log.Path(), append([]byte("bad\n"), original...), 0o600))
	_, _, err = summaryRecords(dir, id, summaryKey(dir, id))
	require.ErrorIs(t, err, compaction.ErrMismatch)
	// Long logs remain readable through the ordinary streaming path.
	require.NoError(t, os.WriteFile(log.Path(), original, 0o600))
	f, err := os.OpenFile(log.Path(), os.O_WRONLY, 0)
	require.NoError(t, err)
	_, err = f.WriteAt([]byte("\n"), maxSummaryBytes)
	require.NoError(t, err)
	require.NoError(t, f.Close())
	require.Empty(t, summaryKey(dir, id))
	last, _, err := log.Last()
	require.NoError(t, err)
	require.Equal(t, &rec, last)
	require.NoError(t, os.WriteFile(log.Path(), original, 0o600))
	link := filepath.Join(dir, id+".rewind.jsonl")
	require.NoError(t, os.Symlink(filepath.Join(dir, "missing"), link))
	require.Empty(t, summaryKey(dir, id))
}

func TestCheckpointSummaryRefusesSpecialFiles(t *testing.T) {
	t.Parallel()

	for _, kind := range []string{"symlink", "fifo", "directory"} {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			log := compaction.OpenLog(dir, "test")
			path := log.Path()
			switch kind {
			case "symlink":
				target := filepath.Join(dir, "target")
				require.NoError(t, os.WriteFile(target, []byte("valid\n"), 0o600))
				require.NoError(t, os.Symlink(target, path))
			case "fifo":
				require.NoError(t, syscall.Mkfifo(path, 0o600))
			case "directory":
				require.NoError(t, os.Mkdir(path, 0o700))
			}
			checked := make(chan bool, 1)
			go func() {
				key := summaryKey(dir, "test")
				_, _, err := log.Records()
				checked <- key == "" && err != nil
			}()
			select {
			case refused := <-checked:
				require.True(t, refused)
			case <-time.After(2 * time.Second):
				if f, err := os.OpenFile(path, os.O_WRONLY|syscall.O_NONBLOCK, 0); err == nil {
					_ = f.Close()
				}
				t.Fatal("compaction lookup waited on a special file")
			}
		})
	}
}

func TestCheckpointDescriptorMustMatchValidatedSession(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	path := filepath.Join(dir, "test.session.jsonl")
	data := []byte("original\n")
	require.NoError(t, os.WriteFile(path, data, 0o600))
	original, err := os.Stat(path)
	require.NoError(t, err)
	prefix := &restoredPrefix{Checkpoint: &localfile.Checkpoint{File: original}}
	saved := path + ".saved"
	require.NoError(t, os.Rename(path, saved))
	// Match the validated size and timestamp but use a different file.
	other := []byte("different")
	require.Len(t, other, len(data))
	require.NoError(t, os.WriteFile(path, other, 0o600))
	require.NoError(t, os.Chtimes(path, original.ModTime(), original.ModTime()))
	_, _, err = openSessionLog(path, prefix)
	require.ErrorIs(t, err, compaction.ErrMismatch)
	got, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, other, got, "do not trim the replacement's incomplete line")
	replacement, err := os.Open(path)
	require.NoError(t, err)
	defer replacement.Close()
	require.NoError(t, os.Rename(saved, path))
	require.True(t, prefix.Current(path))
	_, err = committedSize(replacement, prefix)
	require.ErrorIs(t, err, compaction.ErrMismatch, "the name alone matches again")
	require.NoError(t, os.Rename(path, saved))
	require.NoError(t, os.Symlink(saved, path))
	_, _, err = openSessionLog(path, nil)
	require.Error(t, err)
	require.NoError(t, os.Remove(path))
	require.NoError(t, os.Rename(saved, path))
	require.NoError(t, os.Truncate(path, original.Size()+1))
	_, _, err = openSessionLog(path, prefix)
	require.ErrorIs(t, err, compaction.ErrMismatch)
}

func TestCheckpointMissingSummaryIsMismatch(t *testing.T) {
	t.Parallel()

	c := &compactor{anchor: &resumeAnchor{}}
	input := []llm.Item{{}}
	_, err := c.historyForSummary(t.Context(), input, &compactionAsk{})
	require.ErrorIs(t, err, compaction.ErrMismatch)
	_, _, err = c.projectLocked(input)
	require.ErrorIs(t, err, compaction.ErrMismatch)
}
