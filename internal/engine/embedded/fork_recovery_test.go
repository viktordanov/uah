package embedded

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/compaction"
)

// Leave the actual files and hard links that survive process exit, at
// each boundary of publication. No process holds the stage lock now.
func interruptedFork(t *testing.T, dir, id string, public ...string) string {
	t.Helper()
	stage := filepath.Join(dir, ".uah-fork-v1")
	require.NoError(t, os.Mkdir(stage, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(stage, ".pending-"+id), nil, 0o600))
	history := forkHistory{records: []compaction.Record{{Covered: 1, Hash: "hash", Summary: "old"}}}
	require.NoError(t, writeFork(t.Context(), history, dir, "parent", stage, id))
	for _, suffix := range []string{".websearch.jsonl", ".effortupdates.json", ".forktmp"} {
		require.NoError(t, os.WriteFile(filepath.Join(stage, id+suffix), []byte("old"), 0o600))
	}
	for _, suffix := range public {
		name := id + suffix
		require.NoError(t, os.Link(filepath.Join(stage, name), filepath.Join(dir, name)))
	}
	return stage
}

func TestCheckpointForkRetryAfterCrash(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		linked []string
	}{
		{"before publication", nil},
		{"after one link", []string{".compaction.jsonl"}},
		{"after sidecars", []string{".compaction.jsonl", ".forktmp", ".websearch.jsonl", ".effortupdates.json"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			stage := interruptedFork(t, dir, "child", tc.linked...)
			fresh := forkHistory{records: []compaction.Record{{Covered: 1, Hash: "hash", Summary: "new"}}}
			require.NoError(t, createFork(t.Context(), fresh, dir, "parent", "child"))
			require.NoDirExists(t, stage)
			require.FileExists(t, filepath.Join(dir, "child.session.jsonl"))
			records, n, err := compaction.OpenLog(dir, "child").Records()
			require.NoError(t, err)
			require.Zero(t, n)
			require.Len(t, records, 1)
			require.Equal(t, "new", records[0].Summary)
			for _, suffix := range []string{".websearch.jsonl", ".effortupdates.json", ".forktmp"} {
				require.NoFileExists(t, filepath.Join(dir, "child"+suffix))
			}
		})
	}
}

func TestCheckpointForkRecoverNextChild(t *testing.T) {
	t.Parallel()
	for _, committed := range []bool{false, true} {
		dir := t.TempDir()
		links := []string{".compaction.jsonl", ".forktmp"}
		if committed {
			links = append(links, ".session.jsonl")
		}
		stage := interruptedFork(t, dir, "earlier", links...)
		summary := compaction.OpenLog(dir, "earlier").Path()
		temp := filepath.Join(dir, "earlier.forktmp")
		require.NoError(t, os.Remove(temp))
		require.NoError(t, os.WriteFile(temp, []byte("replacement"), 0o600))
		require.NoError(t, createFork(t.Context(), forkHistory{}, dir, "parent", "later"))
		require.NoDirExists(t, stage)
		if committed {
			require.FileExists(t, summary)
			require.FileExists(t, filepath.Join(dir, "earlier.session.jsonl"))
		} else {
			require.NoFileExists(t, summary)
		}
		got, err := os.ReadFile(temp)
		require.NoError(t, err)
		require.Equal(t, "replacement", string(got))
	}
}

func TestCheckpointForkBusyPublisher(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	stage := interruptedFork(t, dir, "old", ".compaction.jsonl")
	holder, err := os.Open(stage)
	require.NoError(t, err)
	defer holder.Close()
	require.NoError(t, syscall.Flock(int(holder.Fd()), syscall.LOCK_EX|syscall.LOCK_NB))
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	require.ErrorIs(t, createFork(ctx, forkHistory{}, dir, "parent", "another"), context.DeadlineExceeded)
	require.FileExists(t, compaction.OpenLog(dir, "old").Path())
	require.FileExists(t, filepath.Join(stage, "old.session.jsonl"))
	require.NoError(t, holder.Close())
	require.NoError(t, createFork(t.Context(), forkHistory{}, dir, "parent", "another"))
	require.NoDirExists(t, stage)
	require.NoFileExists(t, compaction.OpenLog(dir, "old").Path())
}

func TestCheckpointForkRejectsForeignStage(t *testing.T) {
	t.Parallel()
	for _, state := range []string{"unknown", "symlink", "unknown file", "linked metadata"} {
		t.Run(state, func(t *testing.T) {
			dir := t.TempDir()
			untouched := filepath.Join(dir, "untouched")
			require.NoError(t, os.WriteFile(untouched, []byte("safe"), 0o600))
			stage := filepath.Join(dir, ".uah-fork-v1")
			switch state {
			case "unknown":
				require.NoError(t, os.Mkdir(stage, 0o700))
				require.NoError(t, os.Link(untouched, filepath.Join(stage, "old.compaction.jsonl")))
			case "symlink":
				require.NoError(t, os.Symlink(dir, stage))
			case "unknown file":
				interruptedFork(t, dir, "old", ".compaction.jsonl")
				require.NoError(t, os.Link(untouched, filepath.Join(stage, "keep")))
			case "linked metadata":
				interruptedFork(t, dir, "old", ".compaction.jsonl")
				name := filepath.Join(stage, "old.forktmp")
				require.NoError(t, os.Remove(name))
				require.NoError(t, os.Symlink(untouched, name))
			}
			require.Error(t, createFork(t.Context(), forkHistory{}, dir, "parent", "another"))
			require.NoFileExists(t, filepath.Join(dir, "another.session.jsonl"))
			if state == "symlink" {
				dst, err := os.Readlink(stage)
				require.NoError(t, err)
				require.Equal(t, dir, dst)
			} else {
				require.DirExists(t, stage)
			}
			got, err := os.ReadFile(untouched)
			require.NoError(t, err)
			require.Equal(t, "safe", string(got))
		})
	}
}

func TestCheckpointForkConcurrentPublication(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	const n = 6
	var group sync.WaitGroup
	errs := make([]error, n)
	for i := range n {
		group.Go(func() {
			errs[i] = createFork(t.Context(), forkHistory{}, dir, "parent", "same")
		})
	}
	group.Wait()
	successes := 0
	for _, err := range errs {
		if err == nil {
			successes++
		} else {
			require.ErrorIs(t, err, fs.ErrExist)
		}
	}
	require.Equal(t, 1, successes)
	require.FileExists(t, filepath.Join(dir, "same.session.jsonl"))
	require.NoDirExists(t, filepath.Join(dir, ".uah-fork-v1"))
}

func TestCheckpointForkRejectsOrphanedPublicMetadata(t *testing.T) {
	t.Parallel()
	// There is no stage proving ownership. A child with no local sidecars
	// must not inherit stale search, effort or compaction state.
	for _, suffix := range []string{".forktmp", ".effortupdates.json", ".websearch.jsonl", ".compaction.jsonl", ".rewind.jsonl", ".checkpoint.json"} {
		t.Run(suffix, func(t *testing.T) {
			dir := t.TempDir()
			name := filepath.Join(dir, "child"+suffix)
			require.NoError(t, os.WriteFile(name, []byte("prior"), 0o600))
			err := createFork(t.Context(), forkHistory{}, dir, "parent", "child")
			require.ErrorIs(t, err, fs.ErrExist)
			require.NoFileExists(t, filepath.Join(dir, "child.session.jsonl"))
			got, err := os.ReadFile(name)
			require.NoError(t, err)
			require.Equal(t, "prior", string(got))
		})
	}
}

func TestCheckpointForkInterruptedPrivateWrite(t *testing.T) {
	t.Parallel()
	// A process can exit during localfile.Create before the initial rename,
	// or after the marker was created and before any data file exists.
	for _, tmp := range []bool{false, true} {
		dir := t.TempDir()
		stage := filepath.Join(dir, ".uah-fork-v1")
		require.NoError(t, os.Mkdir(stage, 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(stage, ".pending-old"), nil, 0o600))
		if tmp {
			require.NoError(t, os.WriteFile(filepath.Join(stage, ".session-3456.tmp"), []byte("partial"), 0o600))
		}
		require.NoError(t, createFork(t.Context(), forkHistory{}, dir, "parent", "child"))
		require.NoDirExists(t, stage)
		require.FileExists(t, filepath.Join(dir, "child.session.jsonl"))
	}
}
