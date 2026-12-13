package session

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

func TestPruneCachesAuthorizationRewrite(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"data", "executable", "action"} {
		t.Run(name, func(t *testing.T) {
			var f cacheFixture
			var path string
			if name == "data" {
				f = cacheSession(t, t.TempDir(), "one", "", time.Hour)
				path = f.payload
			} else {
				f, path = executableCache(t)
				if name == "action" {
					path = cachedAction(t, path, 0)
				}
			}
			dir, err := os.Open(f.dir)
			require.NoError(t, err)
			defer dir.Close()
			info, err := dir.Stat()
			require.NoError(t, err)
			tree, err := inspectCache(t.Context(), dir, diskID(info).device, true)
			require.NoError(t, err)
			require.NotEmpty(t, tree.targets)
			body, err := os.ReadFile(path)
			require.NoError(t, err)
			body[len(body)-1] = '!'
			changed := false
			removed, err := tree.remove(t.Context(), dir, func() bool {
				require.False(t, changed)
				rewriteCacheMetadata(t, path, string(body))
				changed = true
				return true
			})
			require.True(t, changed)
			assert.ErrorIs(t, err, errCachePayloadChanged)
			assert.Zero(t, removed)
			got, readErr := os.ReadFile(path)
			require.NoError(t, readErr)
			assert.Equal(t, body, got)
		})
	}
}

func TestCacheLeaseMissingParent(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"absent", "sidecar", "transcript", "existing lease", "busy lease", "symlink"} {
		t.Run(kind, func(t *testing.T) {
			state := t.TempDir()
			dir := filepath.Join(state, "sessions")
			const parent, child = "missing", "subagent-orphan"
			require.NoError(t, os.Mkdir(dir, 0o700))
			lease := filepath.Join(dir, parent+cacheLeaseSuffix)
			switch kind {
			case "existing lease", "busy lease":
				cacheWrite(t, lease, "")
			case "sidecar":
				cacheWrite(t, sidecarPath(dir, parent), "{}")
			case "transcript":
				cacheWrite(t, filepath.Join(dir, parent+sessionFileSuffix), "{}")
			case "symlink":
				external := filepath.Join(t.TempDir(), "elsewhere")
				cacheWrite(t, external, "{}")
				require.NoError(t, os.Symlink(external, sidecarPath(dir, parent)))
			}
			if kind == "busy lease" {
				held, err := os.Open(lease)
				require.NoError(t, err)
				defer held.Close()
				require.NoError(t, unix.Flock(int(held.Fd()), unix.LOCK_EX|unix.LOCK_NB))
			}
			use, err := beginCacheUse(dir, child, parent)
			defer use.close()
			if kind == "busy lease" {
				require.ErrorIs(t, err, errCacheBusy)
				require.NoFileExists(t, filepath.Join(dir, child+cacheLeaseSuffix))
				return
			}
			require.NoError(t, err)
			require.NotNil(t, use.managed(child))
			if kind != "absent" && kind != "symlink" {
				require.Len(t, use, 2)
				held, err := os.Open(lease)
				require.NoError(t, err)
				defer held.Close()
				require.ErrorIs(t, unix.Flock(int(held.Fd()), unix.LOCK_EX|unix.LOCK_NB), unix.EWOULDBLOCK)
				return
			}
			assert.NoFileExists(t, lease)
			report, err := DiskUsage(t.Context(), state)
			require.NoError(t, err)
			for _, row := range report.Sessions {
				assert.NotEqual(t, parent, row.ID)
			}
			if kind == "absent" {
				_, err = PlanRemoval(state, parent)
				assert.ErrorIs(t, err, ErrNoSession)
			}
		})
	}
}

func TestCacheWatchMappedWrite(t *testing.T) {
	f := cacheSession(t, t.TempDir(), "one", "", time.Hour)
	const from, to = `{"parent":"two"}`, `{"parent":"one"}`
	cacheWrite(t, sidecarPath(f.sessions, "two"), "{}")
	p := sidecarPath(f.sessions, "child")
	cacheWrite(t, p, from)
	file, err := os.OpenFile(p, os.O_RDWR, 0)
	require.NoError(t, err)
	defer file.Close()
	mapping, err := unix.Mmap(int(file.Fd()), 0, len(from), unix.PROT_READ|unix.PROT_WRITE, unix.MAP_SHARED)
	require.NoError(t, err)
	defer unix.Munmap(mapping)
	sessions, idx := f.index(t)
	locks, reason := idx.lockFamily(sessions, f.id)
	defer locks.close()
	require.Empty(t, reason)
	locks.mayWatch = true
	require.True(t, idx.locksCurrent(t.Context(), sessions, f.id, &locks))
	copy(mapping, to)
	require.NoError(t, unix.Msync(mapping, unix.MS_SYNC))
	dir, err := openCacheSessions(f.sessions)
	require.NoError(t, err)
	defer dir.Close()
	stamp, err := recordStamp(dir, filepath.Base(p))
	require.NoError(t, err)
	old := idx.sidecars["child"].stamp
	t.Logf("watch=%t, ctime updated=%t, mtime updated=%t", locks.watch != nil, old.changed != stamp.changed, old.modified != stamp.modified)
	require.False(t, idx.locksCurrent(t.Context(), dir, f.id, &locks))
}
