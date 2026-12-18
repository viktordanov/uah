package session

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// A process starting in parallel can briefly inherit the open file
// description before exec. A duplicate holds it alive without a timing race.
func TestPickerCacheReleasesSharedDescriptor(t *testing.T) {
	t.Parallel()
	state := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(state, "sessions"), 0o700))
	first := openPickerCache(state, parallelListingSize)
	require.NotNil(t, first)
	require.Nil(t, first.old, "a missing cache makes this process the builder")
	dup, err := unix.FcntlInt(first.dir.Fd(), unix.F_DUPFD_CLOEXEC, 0)
	require.NoError(t, err)
	defer unix.Close(dup)
	require.Nil(t, openPickerCache(state, parallelListingSize), "a second cold builder must not start")

	first.close()
	// Make the next picker cold again, so it needs the build lock.
	require.NoError(t, os.Remove(filepath.Join(state, "cache", pickerFile)))
	next := openPickerCache(state, parallelListingSize)
	require.NotNil(t, next, "a duplicate descriptor must not keep the build lock")
	next.close()
}

// The picker reads rows in parallel and appends runless sessions after
// indexed ones. Neither may decide the order of equal activity times,
// or --last and the first picker row could name different sessions.
func TestPickerOrdersTiesByID(t *testing.T) {
	t.Parallel()
	state := t.TempDir()
	sessions := filepath.Join(state, "sessions")
	require.NoError(t, os.Mkdir(sessions, 0o700))
	at := time.Unix(100, 0)
	var runs []Info
	for i := range parallelListingSize + 2 {
		id := fmt.Sprintf("chat-%03d", parallelListingSize+1-i) // descending IDs
		require.NoError(t, os.WriteFile(filepath.Join(sessions, id+sidecarSuffix), []byte(`{"source":"tui"}`), 0o600))
		runs = append(runs, Info{ID: id, Runs: 1, LastActivity: at})
	}
	runs[len(runs)-1].LastActivity = at.Add(time.Second)
	for range 2 { // cold, then with the cache file
		rows, err := PickerFromRuns(state, slices.Clone(runs))
		require.NoError(t, err)
		require.Len(t, rows, len(runs))
		require.Equal(t, "chat-000", rows[0].ID, "the newest session comes first")
		require.Equal(t, "chat-001", rows[1].ID, "then equal times by ID")
		require.True(t, slices.IsSortedFunc(rows, ByActivity))
	}
}

func TestByActivity(t *testing.T) {
	t.Parallel()
	at := time.Unix(100, 0)
	infos := []Info{
		{ID: "b", LastActivity: at}, {ID: "old", LastActivity: at.Add(-time.Second)},
		{ID: "c", LastActivity: at}, {ID: "new", LastActivity: at.Add(time.Second)}, {ID: "a", LastActivity: at},
	}
	slices.SortFunc(infos, ByActivity)
	var ids []string
	for _, in := range infos {
		ids = append(ids, in.ID)
	}
	require.Equal(t, []string{"new", "a", "b", "c", "old"}, ids)
}
