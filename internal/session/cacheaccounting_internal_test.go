package session

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

func TestPruneCachesRepopulatedAfterRemoval(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"final unlink", "reopened while processing another cache"} {
		t.Run(name, func(t *testing.T) {
			f := cacheSession(t, t.TempDir(), "first", "", 4*time.Hour)
			var budget int64
			if name != "final unlink" {
				next := cacheSession(t, f.state, "next", "", time.Hour)
				budget = 4 // Removing the first cache appears to put us below budget.
				t.Cleanup(func() { assert.FileExists(t, next.payload) })
			}

			// A genuine session may take the lease as soon as the prune
			// finishes with this cache. Rebuild even the exact same key.
			ctx := afterCacheUnlink{Context: t.Context(), first: f.payload}
			ctx.change = sync.OnceFunc(func() {
				use, err := beginCacheUse(f.sessions, f.id, "")
				require.NoError(t, err)
				if name == "final unlink" {
					defer use.close()
				} else {
					t.Cleanup(use.close)
				}
				require.NoError(t, use.managed(f.id).PrepareGoCache(f.sessions, f.id, TempDirName, cacheBuild))
				require.Equal(t, f.payload, cacheData(t, f.dir, "abc"))
			})
			report, err := PruneCaches(ctx, f.state, CachePolicy{Delete: true, Budget: &budget})
			assert.ErrorContains(t, err, "cannot determine cache budget")
			assert.Equal(t, int64(3), report.Selected)
			assert.Equal(t, int64(3), report.Removed)
			assert.Zero(t, report.OverBudget)
			assert.FileExists(t, f.payload)
			fresh := f.prune(t, CachePolicy{Budget: &budget})
			assert.Equal(t, report.Managed, fresh.Managed)
			assert.Greater(t, fresh.Managed, budget)
		})
	}
}

// Trigger a change after the preview has released its verification locks.
type afterCacheSelection struct {
	context.Context

	report *CachePrune
	change func()
}

func (ctx afterCacheSelection) Err() error {
	if ctx.report.Selected > 0 {
		ctx.change()
	}

	return ctx.Context.Err()
}

func TestPruneCachesChangedAfterPreviewSelection(t *testing.T) {
	t.Parallel()
	f := cacheSession(t, t.TempDir(), "selected", "", time.Hour)
	sessions, idx := f.index(t)
	require.NoError(t, lockCachePrune(sessions))
	out := CachePrune{DryRun: true}
	require.NoError(t, out.discover(t.Context(), sessions, idx))
	var added string
	ctx := afterCacheSelection{Context: t.Context(), report: &out}
	ctx.change = sync.OnceFunc(func() { added = cacheData(t, f.dir, "added") })
	err := out.apply(ctx, sessions, idx, CachePolicy{Budget: new(int64)}, time.Now())
	assert.ErrorContains(t, err, "cannot determine cache budget")
	assert.Equal(t, int64(3), out.Selected)
	assert.Zero(t, out.Removed)
	assert.Zero(t, out.OverBudget)
	assert.FileExists(t, f.payload)
	assert.FileExists(t, added)
}

func executableCache(t *testing.T) (cacheFixture, string) {
	t.Helper()
	f := cacheSession(t, t.TempDir(), "protected", "", time.Hour)
	require.NoError(t, os.Rename(f.payload, f.payload+".tmp"))
	require.NoError(t, os.Mkdir(f.payload, 0o700))
	program := filepath.Join(f.payload, "program")
	require.NoError(t, os.Rename(f.payload+".tmp", program))
	require.NoError(t, os.Chmod(program, 0o700))

	return f, program
}

func TestPruneCachesMixedExecutableDirectory(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"notes", "symlink", "FIFO", "active"} {
		t.Run(name, func(t *testing.T) {
			f, program := executableCache(t)
			eligible := cacheSession(t, f.state, "eligible", "", 2*time.Hour)
			extra := filepath.Join(f.payload, "extra")
			switch name {
			case "symlink":
				external := filepath.Join(t.TempDir(), "other")
				cacheWrite(t, external, "unrelated executable")
				require.NoError(t, os.Chmod(external, 0o700))
				require.NoError(t, os.Symlink(external, extra))
				t.Cleanup(func() { assert.FileExists(t, external) })
			case "FIFO":
				require.NoError(t, unix.Mkfifo(extra, 0o700))
			default:
				cacheWrite(t, extra, "unrelated file")
			}
			if name == "active" {
				use, err := beginCacheUse(f.sessions, f.id, "")
				require.NoError(t, err)
				defer use.close()
			}
			within := f.prune(t, CachePolicy{Delete: true, Budget: new(int64(7))})
			assert.Equal(t, int64(6), within.Managed)
			assert.Zero(t, within.Selected)
			assert.Zero(t, within.Removed)
			for _, remove := range []bool{false, true} {
				out := f.prune(t, CachePolicy{Delete: remove, Budget: new(int64(2))})
				assert.Equal(t, int64(6), out.Managed)
				assert.Equal(t, int64(3), out.Selected)
				assert.Equal(t, int64(1), out.OverBudget)
				require.Len(t, out.Caches, 2)
				for _, item := range out.Caches {
					if item.Session == f.id {
						assert.Equal(t, int64(3), item.Bytes)
						assert.False(t, item.Incomplete)
						assert.Equal(t, skipCache, item.Action)
						assert.NotEmpty(t, item.Reason)
					}
				}
				if remove {
					assert.Equal(t, int64(3), out.Removed)
					assert.NoFileExists(t, eligible.payload)
				} else {
					assert.Zero(t, out.Removed)
					assert.FileExists(t, eligible.payload)
				}
				assert.FileExists(t, program)
				_, err := os.Lstat(extra)
				assert.NoError(t, err)
			}
		})
	}
}

func TestPruneCachesAmbiguousExecutableDirectory(t *testing.T) {
	t.Parallel()
	f, program := executableCache(t)
	eligible := cacheSession(t, f.state, "eligible", "", 2*time.Hour)
	extra := filepath.Join(f.payload, "another")
	cacheWrite(t, extra, "unrelated executable")
	require.NoError(t, os.Chmod(extra, 0o700))
	for _, remove := range []bool{false, true} {
		report, err := PruneCaches(t.Context(), f.state, CachePolicy{Delete: remove, Budget: new(int64)})
		assert.ErrorContains(t, err, "cannot determine cache budget")
		assert.Zero(t, report.Selected)
		assert.Zero(t, report.Removed)
	}
	out := f.prune(t, CachePolicy{OlderThan: time.Minute})
	require.Len(t, out.Caches, 2)
	require.Equal(t, f.id, out.Caches[0].Session)
	assert.True(t, out.Caches[0].Incomplete)
	assert.Equal(t, cacheUnmeasured, out.Caches[0].Reason)
	assert.Equal(t, skipCache, out.Caches[0].Action)
	assert.FileExists(t, program)
	assert.FileExists(t, extra)
	assert.FileExists(t, eligible.payload)
}
