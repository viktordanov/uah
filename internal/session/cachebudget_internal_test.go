package session

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

func TestPruneCachesBudgetsProtectedOutputs(t *testing.T) {
	t.Parallel()
	for _, what := range []string{"root", "bucket", "output", "umask 0002", "executable", "hard link", "symlink and FIFO"} {
		t.Run(what, func(t *testing.T) {
			f := cacheSession(t, t.TempDir(), "protected", "", time.Hour)
			eligible := cacheSession(t, f.state, "eligible", "", 2*time.Hour)
			bucket := filepath.Dir(f.payload)
			switch what {
			case "root":
				require.NoError(t, os.Chmod(f.dir, 0o775))
			case "bucket":
				require.NoError(t, os.Chmod(bucket, 0o775))
			case "output":
				require.NoError(t, os.Chmod(f.payload, 0o664))
			case "umask 0002":
				require.NoError(t, os.Chmod(bucket, 0o775))
				require.NoError(t, os.Chmod(f.payload, 0o664))
			case "executable":
				require.NoError(t, os.Rename(f.payload, f.payload+".tmp"))
				require.NoError(t, os.Mkdir(f.payload, 0o700))
				require.NoError(t, os.Chmod(f.payload, 0o775))
				program := filepath.Join(f.payload, "program")
				require.NoError(t, os.Rename(f.payload+".tmp", program))
				require.NoError(t, os.Chmod(program, 0o775))
				f.payload = program
			case "hard link":
				require.NoError(t, os.Link(f.payload, filepath.Join(t.TempDir(), "keep")))
			case "symlink and FIFO":
				external := t.TempDir()
				cacheWrite(t, filepath.Join(external, strings.Repeat("0", 64)+"-d"), "external")
				require.NoError(t, os.Symlink(external, filepath.Join(f.dir, "00")))
				require.NoError(t, unix.Mkfifo(filepath.Join(bucket, filepath.Base(bucket)+strings.Repeat("0", 62)+"-a"), 0o600))
			}
			budget := int64(3)
			preview := f.prune(t, CachePolicy{Budget: &budget})
			require.Len(t, preview.Caches, 2)
			assert.Equal(t, int64(6), preview.Managed)
			assert.Equal(t, int64(3), preview.Selected)
			assert.Zero(t, preview.OverBudget)
			assert.FileExists(t, eligible.payload)
			for _, item := range preview.Caches {
				assert.Equal(t, int64(3), item.Bytes)
				if item.Session == f.id {
					assert.Equal(t, managedCache, item.Kind)
					assert.Equal(t, skipCache, item.Action)
					assert.NotEmpty(t, item.Reason)
				}
			}
			budget = 2
			report := f.prune(t, CachePolicy{Budget: &budget, Delete: true})
			assert.Equal(t, int64(6), report.Managed)
			assert.Equal(t, int64(3), report.Removed)
			assert.Equal(t, int64(1), report.OverBudget)
			assert.NoFileExists(t, eligible.payload)
			assert.FileExists(t, f.payload)
		})
	}
}

func TestPruneCachesStopsBudgetBeforeUnreadablePayload(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root bypasses directory read permissions")
	}
	for _, name := range []string{"session", "scratch", "parent", "cache", "bucket"} {
		t.Run(name, func(t *testing.T) {
			f := cacheSession(t, t.TempDir(), "protected", "", time.Hour)
			eligible := cacheSession(t, f.state, "eligible", "", 2*time.Hour)
			temp := TempDir(f.sessions, f.id)
			path := map[string]string{
				"session": filepath.Dir(temp), "scratch": temp, "parent": filepath.Dir(f.dir),
				"cache": f.dir, "bucket": filepath.Dir(f.payload),
			}[name]
			require.NoError(t, os.Chmod(path, 0))
			t.Cleanup(func() { require.NoError(t, os.Chmod(path, 0o700)) })
			report, err := PruneCaches(t.Context(), f.state, CachePolicy{Budget: new(int64), Delete: true})
			require.ErrorContains(t, err, "cannot determine cache budget")
			assert.Zero(t, report.Removed)
			assert.FileExists(t, eligible.payload)
			preview := f.prune(t, CachePolicy{OlderThan: time.Minute})
			require.Len(t, preview.Caches, 2)
			for _, item := range preview.Caches {
				if item.Session == f.id {
					assert.Equal(t, cacheUnmeasured, item.Reason)
					assert.Equal(t, skipCache, item.Action)
				}
			}
		})
	}
}

func TestPruneCachesRechecksPrivateBucket(t *testing.T) {
	t.Parallel()
	f := cacheSession(t, t.TempDir(), "one", "", time.Hour)
	dir, err := os.Open(f.dir)
	require.NoError(t, err)
	defer dir.Close()
	info, err := dir.Stat()
	require.NoError(t, err)
	tree, err := inspectCache(t.Context(), dir, diskID(info).device, true)
	require.NoError(t, err)
	require.Len(t, tree.targets, 1)
	require.NoError(t, os.Chmod(filepath.Dir(f.payload), 0o775))
	n, err := tree.remove(t.Context(), dir, func() bool { return true })
	assert.ErrorIs(t, err, os.ErrPermission)
	assert.Zero(t, n)
	assert.FileExists(t, f.payload)
}
