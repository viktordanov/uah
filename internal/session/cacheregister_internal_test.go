package session

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPrepareGoCacheRetriesRegistration(t *testing.T) {
	t.Parallel()
	for _, phase := range []string{"partial marker", "record write", "before publication", "empty destination", "occupied destination", "link destination"} {
		t.Run(phase, func(t *testing.T) {
			sessions := filepath.Join(t.TempDir(), "sessions")
			const id = "one"
			for _, scratch := range ScratchDirNames() {
				require.NoError(t, os.MkdirAll(filepath.Join(sessions, "operations", id, scratch), 0o700))
			}
			require.NoError(t, prepareTestCache(sessions, id, TempDirName, cacheBuild))
			first := cacheData(t, GoCachePath(TempDir(sessions, id)), "keep the first cache")
			store, err := openCacheSessions(sessions)
			require.NoError(t, err)
			defer store.Close()
			record, err := readCacheRecord(store, id)
			require.NoError(t, err)
			require.Len(t, record.Caches, 1)
			other := record.Caches[0]
			parent, err := cacheParent(store, id, ReviewTempDirName, true)
			require.NoError(t, err)
			defer parent.Close()
			target := GoCachePath(ReviewTempDir(sessions, id))

			switch phase {
			case "partial marker":
				// Process stopped before writing a complete ID.
				cacheWrite(t, filepath.Join(parent.Name(), ".go-build-abandoned", cacheIDFile), "partial")
			case "record write":
				// Fail the actual record creation after the marker is synced,
				// even on test runners with permission to write read-only dirs.
				blocked, err := os.Open(filepath.Join(sessions, id+cacheRecordSuffix))
				require.NoError(t, err)
				defer blocked.Close()
				_, err = record.stage(blocked, parent, ReviewTempDirName)
				require.Error(t, err)
				got, err := readCacheRecord(store, id)
				require.NoError(t, err)
				require.Equal(t, []cacheDirectory{other}, got.Caches)
			default:
				name, err := record.stage(store, parent, ReviewTempDirName)
				require.NoError(t, err)
				saved, err := readCacheRecord(store, id)
				require.NoError(t, err)
				require.Equal(t, record, saved)
				require.Contains(t, saved.Caches, other)
				assert.NoDirExists(t, target)
				if phase != "before publication" {
					checkCacheCollision(t, sessions, id, parent, name, target, phase)
				}
			}
			assert.NoDirExists(t, target)
			require.NoError(t, prepareTestCache(sessions, id, ReviewTempDirName, cacheBuild))
			require.NoError(t, prepareTestCache(sessions, id, TempDirName, cacheBuild))
			got, err := readCacheRecord(store, id)
			require.NoError(t, err)
			require.Len(t, got.Caches, 2)
			assert.Contains(t, got.Caches, other)
			assert.FileExists(t, first)
			assert.FileExists(t, filepath.Join(target, cacheIDFile))
			if len(record.Caches) == 2 {
				assert.NotContains(t, got.Caches, record.Caches[1], "the abandoned staging directory is never adopted")
			}
		})
	}
}

func checkCacheCollision(t *testing.T, sessions, id string, parent *os.File, name, target, phase string) {
	t.Helper()
	if phase == "link destination" {
		require.NoError(t, os.Symlink(t.TempDir(), target))
	} else {
		require.NoError(t, os.Mkdir(target, 0o700))
	}
	if phase == "occupied destination" {
		cacheWrite(t, filepath.Join(target, "notes"), "preserve this")
	}
	before, err := os.Lstat(target)
	require.NoError(t, err)
	require.Error(t, publishCache(int(parent.Fd()), name))
	require.Error(t, prepareTestCache(sessions, id, ReviewTempDirName, cacheBuild))
	after, err := os.Lstat(target)
	require.NoError(t, err)
	assert.True(t, os.SameFile(before, after))
	assert.NoFileExists(t, filepath.Join(target, cacheIDFile))
	if phase == "occupied destination" {
		data, err := os.ReadFile(filepath.Join(target, "notes"))
		require.NoError(t, err)
		assert.Equal(t, "preserve this", string(data))
	}
	require.NoError(t, os.Rename(target, target+".kept"))
}

func TestPrepareGoCacheRetriesRecordPermissionFailure(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root bypasses directory write permissions")
	}
	sessions := filepath.Join(t.TempDir(), "sessions")
	const id = "one"
	require.NoError(t, os.MkdirAll(ReviewTempDir(sessions, id), 0o700))
	require.NoError(t, os.MkdirAll(TempDir(sessions, id), 0o700))
	require.NoError(t, prepareTestCache(sessions, id, ReviewTempDirName, cacheBuild))
	manifest := filepath.Join(sessions, id+cacheRecordSuffix)
	before, err := os.ReadFile(manifest)
	require.NoError(t, err)
	require.NoError(t, os.Chmod(sessions, 0o500))
	err = prepareTestCache(sessions, id, TempDirName, cacheBuild)
	require.NoError(t, os.Chmod(sessions, 0o700))
	require.ErrorIs(t, err, os.ErrPermission)
	assert.NoDirExists(t, GoCachePath(TempDir(sessions, id)))
	after, err := os.ReadFile(manifest)
	require.NoError(t, err)
	assert.Equal(t, before, after)
	require.NoError(t, prepareTestCache(sessions, id, TempDirName, cacheBuild))
	require.NoError(t, prepareTestCache(sessions, id, ReviewTempDirName, cacheBuild))
}
