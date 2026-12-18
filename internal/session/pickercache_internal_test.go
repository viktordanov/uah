package session

import (
	"os"
	"path/filepath"
	"testing"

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
