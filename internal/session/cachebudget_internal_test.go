package session

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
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

// Move a real trim into the gap between discovery and the first action.
// The original count is six bytes, the actual remainder is already three.
// A protected cache still contributes to the total used by other sessions.
func TestPruneCachesBudgetAfterTrim(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"oldest", "reopened", "became active", "already active", "recent", "pinned"} {
		t.Run(scenario, func(t *testing.T) {
			age := 4 * time.Hour
			if scenario == "recent" {
				age = time.Hour
			}
			trimmed := cacheSession(t, t.TempDir(), "trimmed", "", age)
			keep := cacheSession(t, trimmed.state, "keep", "", 3*time.Hour)
			start := func() cacheUse {
				use, err := beginCacheUse(trimmed.sessions, trimmed.id, "")
				require.NoError(t, err)
				return use
			}
			switch scenario {
			case "already active":
				defer start().close()
			case "pinned":
				cacheWrite(t, filepath.Join(trimmed.dir, cachePin), "")
			}
			sessions, idx := trimmed.index(t)
			require.NoError(t, lockCachePrune(sessions))
			var out CachePrune
			require.NoError(t, out.discover(t.Context(), sessions, idx))
			require.Equal(t, int64(6), out.Managed)
			slices.SortFunc(out.Caches, func(a, b CacheItem) int { return a.LastUsed.Compare(b.LastUsed) })
			switch scenario {
			case "reopened":
				start().close()
			case "became active":
				defer start().close()
			}
			require.NoError(t, os.Remove(trimmed.payload))
			for _, del := range []bool{false, true} {
				plan := CachePolicy{Delete: del, Budget: new(int64(3)), OlderThan: 2 * time.Hour}
				report := out
				report.Caches = slices.Clone(out.Caches)
				err := report.apply(t.Context(), sessions, idx, plan, time.Now())
				assert.Zero(t, report.Removed)
				assert.Zero(t, report.Selected)
				assert.Zero(t, report.OverBudget, "no exact overage after a trim")
				assert.FileExists(t, keep.payload)
				require.ErrorContains(t, err, "cannot determine cache budget")
			}
			// An age-only pass does not depend on the trimmed cache's size.
			require.NoError(t, out.apply(t.Context(), sessions, idx, CachePolicy{Delete: true, OlderThan: 2 * time.Hour}, time.Now()))
			assert.Equal(t, int64(3), out.Removed)
			assert.NoFileExists(t, keep.payload)
		})
	}
}

func TestPruneCachesTrimDuringBudgetDeletion(t *testing.T) {
	t.Parallel()
	cold := cacheSession(t, t.TempDir(), "first", "", 3*time.Hour)
	trimmed := cacheSession(t, cold.state, "second", "", 2*time.Hour)
	warm := cacheSession(t, cold.state, "third", "", time.Hour)
	ctx := afterCacheUnlink{Context: t.Context(), first: cold.payload}
	ctx.change = sync.OnceFunc(func() { require.NoError(t, os.Remove(trimmed.payload)) })
	report, err := PruneCaches(ctx, cold.state, CachePolicy{Delete: true, Budget: new(int64(3))})
	assert.Equal(t, int64(3), report.Removed)
	assert.Equal(t, int64(3), report.Selected)
	assert.Zero(t, report.OverBudget)
	assert.FileExists(t, warm.payload)
	require.ErrorContains(t, err, "cannot determine cache budget")
	assert.Zero(t, cold.prune(t, CachePolicy{Delete: true, Budget: new(int64(3))}).Removed, "a fresh pass can take the lock")
}

func TestPruneCachesUnreadablePathAndRecord(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root bypasses directory read permissions")
	}
	for _, where := range []string{"session", "scratch", "root", "cache", "absent record", "invalid record"} {
		t.Run(where, func(t *testing.T) {
			hidden := cacheSession(t, t.TempDir(), "hidden", "", time.Hour)
			keep := cacheSession(t, hidden.state, "keep", "", 2*time.Hour)
			path := TempDir(hidden.sessions, hidden.id)
			switch where {
			case "session":
				path = filepath.Dir(path)
			case "root":
				path = filepath.Dir(hidden.dir)
			case "cache":
				path = hidden.dir
			}
			record := filepath.Join(hidden.sessions, hidden.id+cacheRecordSuffix)
			switch where {
			case "absent record":
				require.NoError(t, os.Remove(record))
			case "invalid record":
				cacheWrite(t, record, "{}")
			default:
				require.NoError(t, os.Chmod(record, 0))
				t.Cleanup(func() { require.NoError(t, os.Chmod(record, 0o600)) })
			}
			require.NoError(t, os.Chmod(path, 0))
			t.Cleanup(func() { require.NoError(t, os.Chmod(path, 0o700)) })
			if where == "absent record" || where == "invalid record" {
				assert.Equal(t, int64(3), hidden.deleteAll(t).Removed)
				return
			}
			for _, del := range []bool{false, true} {
				report, err := PruneCaches(t.Context(), hidden.state, CachePolicy{Delete: del, Budget: new(int64)})
				assert.ErrorContains(t, err, "cannot determine cache budget")
				assert.Zero(t, report.Removed)
				assert.FileExists(t, keep.payload)
			}
			preview, err := PruneCaches(t.Context(), hidden.state, CachePolicy{OlderThan: time.Minute})
			require.ErrorContains(t, err, "cannot verify unique ownership")
			assert.Zero(t, preview.Selected)
			assert.FileExists(t, keep.payload)
			// Once the record is readable, an inaccessible cache only
			// blocks itself in an age-based pass.
			require.NoError(t, os.Chmod(record, 0o600))
			preview = hidden.prune(t, CachePolicy{OlderThan: time.Minute})
			require.Len(t, preview.Caches, 2)
			require.Equal(t, hidden.id, preview.Caches[0].Session)
			assert.True(t, preview.Caches[0].Incomplete)
			assert.Equal(t, skipCache, preview.Caches[0].Action)
			assert.Equal(t, cacheUnmeasured, preview.Caches[0].Reason)
			assert.Equal(t, int64(3), preview.Selected)
		})
	}
}

// Changed activity must protect the observed cache without preventing
// independent eviction when its payload count can still be established.
func TestPruneCachesBudgetStableProtectedBytes(t *testing.T) {
	t.Parallel()
	for _, change := range []string{"pin", "open", "reopen", "history"} {
		t.Run(change, func(t *testing.T) {
			protected := cacheSession(t, t.TempDir(), "protected", "", 3*time.Hour)
			eligible := cacheSession(t, protected.state, "eligible", "", 2*time.Hour)
			sessions, idx := protected.index(t)
			require.NoError(t, lockCachePrune(sessions))
			var out CachePrune
			require.NoError(t, out.discover(t.Context(), sessions, idx))
			slices.SortFunc(out.Caches, func(a, b CacheItem) int { return a.LastUsed.Compare(b.LastUsed) })
			switch change {
			case "pin":
				cacheWrite(t, filepath.Join(protected.dir, cachePin), "")
			case "history":
				now := time.Now()
				require.NoError(t, os.Chtimes(filepath.Join(protected.sessions, protected.id+sessionFileSuffix), now, now))
			default:
				use, err := beginCacheUse(protected.sessions, protected.id, "")
				require.NoError(t, err)
				if change == "open" {
					defer use.close()
				} else {
					use.close()
				}
			}
			require.NoError(t, out.apply(t.Context(), sessions, idx, CachePolicy{Delete: true, Budget: new(int64(3))}, time.Now()))
			require.Equal(t, int64(3), out.Removed)
			require.Equal(t, skipCache, out.Caches[0].Action)
			require.NotEmpty(t, out.Caches[0].Reason)
			assert.FileExists(t, protected.payload)
			assert.NoFileExists(t, eligible.payload)
		})
	}
}

func TestPruneCachesLastCandidateChanges(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"alone", "followed by recent", "followed by pinned", "after selection"} {
		t.Run(name, func(t *testing.T) {
			last := cacheSession(t, t.TempDir(), "last", "", 4*time.Hour)
			var selected int64
			switch name {
			case "followed by recent":
				cacheSession(t, last.state, "recent", "", time.Hour)
			case "followed by pinned":
				pinned := cacheSession(t, last.state, "pinned", "", 3*time.Hour)
				cacheWrite(t, filepath.Join(pinned.dir, cachePin), "")
			case "after selection":
				cacheSession(t, last.state, "first", "", 5*time.Hour)
				selected = 3
			}
			sessions, idx := last.index(t)
			require.NoError(t, lockCachePrune(sessions))
			var out CachePrune
			require.NoError(t, out.discover(t.Context(), sessions, idx))
			slices.SortFunc(out.Caches, func(a, b CacheItem) int { return a.LastUsed.Compare(b.LastUsed) })
			added := cacheData(t, last.dir, "added")
			for _, del := range []bool{false, true} {
				report := out
				report.Caches = slices.Clone(out.Caches)
				plan := CachePolicy{Delete: del, Budget: new(int64), OlderThan: 2 * time.Hour}
				err := report.apply(t.Context(), sessions, idx, plan, time.Now())
				assert.ErrorContains(t, err, "cannot determine cache budget")
				assert.Zero(t, report.OverBudget, "no exact overage after a change")
				assert.Equal(t, selected, report.Selected)
				if del {
					assert.Equal(t, selected, report.Removed)
				} else {
					assert.Zero(t, report.Removed)
				}
				assert.FileExists(t, last.payload)
				assert.FileExists(t, added)
			}
		})
	}
}

func TestPruneCachesRetainedOverage(t *testing.T) {
	t.Parallel()
	for _, change := range []string{"pinned", "too recent", "after final unlink", "growth"} {
		t.Run(change, func(t *testing.T) {
			cold := cacheSession(t, t.TempDir(), "cold", "", 4*time.Hour)
			protected := cacheSession(t, cold.state, "protected", "", time.Hour)
			if change != "too recent" {
				cacheWrite(t, filepath.Join(protected.dir, cachePin), "")
			}
			sessions, idx := cold.index(t)
			require.NoError(t, lockCachePrune(sessions))
			var out CachePrune
			require.NoError(t, out.discover(t.Context(), sessions, idx))
			require.Equal(t, int64(6), out.Managed)
			slices.SortFunc(out.Caches, func(a, b CacheItem) int { return a.LastUsed.Compare(b.LastUsed) })
			ctx := t.Context()
			trim := func() { require.NoError(t, os.Remove(protected.payload)) }
			switch change {
			case "after final unlink":
				ctx = afterCacheUnlink{Context: ctx, first: cold.payload, change: sync.OnceFunc(trim)}
			case "growth":
				cacheData(t, protected.dir, "added")
			default:
				trim()
			}
			for _, remove := range []bool{false, true} {
				if change == "after final unlink" && !remove {
					continue
				}
				report := out
				report.Caches = slices.Clone(out.Caches)
				err := report.apply(ctx, sessions, idx, CachePolicy{Delete: remove, Budget: new(int64), OlderThan: 2 * time.Hour}, time.Now())
				require.ErrorContains(t, err, "cannot determine cache budget")
				assert.Zero(t, report.OverBudget)
				assert.Equal(t, int64(3), report.Selected)
				if remove {
					assert.Equal(t, int64(3), report.Removed)
					assert.NoFileExists(t, cold.payload)
				} else {
					assert.Zero(t, report.Removed)
					assert.FileExists(t, cold.payload)
				}
			}
		})
	}
}

func TestPruneCachesRetainedGrowthAfterFinalUnlink(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		budget int64
		empty  bool
	}{
		{"at limit", 3, false},
		{"below limit", 5, false},
		{"previously empty", 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cold := cacheSession(t, t.TempDir(), "cold", "", 4*time.Hour)
			pinned := cacheSession(t, cold.state, "pinned", "", time.Hour)
			cacheWrite(t, filepath.Join(pinned.dir, cachePin), "")
			if tc.empty {
				require.NoError(t, os.Remove(pinned.payload))
			}
			var added string
			ctx := afterCacheUnlink{Context: t.Context(), first: cold.payload}
			ctx.change = sync.OnceFunc(func() { added = cacheData(t, pinned.dir, "added") })
			report, err := PruneCaches(ctx, cold.state, CachePolicy{Budget: &tc.budget, Delete: true})
			assert.ErrorContains(t, err, "cannot determine cache budget")
			assert.Equal(t, int64(3), report.Selected)
			assert.Equal(t, int64(3), report.Removed)
			assert.Zero(t, report.OverBudget)
			assert.NoFileExists(t, cold.payload)
			assert.FileExists(t, added)
			fresh := cold.prune(t, CachePolicy{Budget: &tc.budget})
			assert.Equal(t, report.Managed-3+5-tc.budget, fresh.OverBudget)
		})
	}
}

// A preview can share its original inventory across selections. It
// still has to catch a trim before returning a plan. Deletion must stop
// *before* the second selection, without using that preview shortcut.
func TestPruneCachesBudgetLateTrim(t *testing.T) {
	t.Parallel()
	for _, remove := range []bool{false, true} {
		first := cacheSession(t, t.TempDir(), "oldest", "", 4*time.Hour)
		next := cacheSession(t, first.state, "next", "", 3*time.Hour)
		protected := cacheSession(t, first.state, "pinned", "", time.Hour)
		cacheWrite(t, filepath.Join(protected.dir, cachePin), "")
		sessions, idx := first.index(t)
		require.NoError(t, lockCachePrune(sessions))
		out := CachePrune{DryRun: !remove}
		require.NoError(t, out.discover(t.Context(), sessions, idx))
		slices.SortFunc(out.Caches, func(a, b CacheItem) int { return a.LastUsed.Compare(b.LastUsed) })
		ctx := afterCacheSelection{Context: t.Context(), report: &out}
		ctx.change = sync.OnceFunc(func() { require.NoError(t, os.Truncate(protected.payload, 0)) })
		err := out.apply(ctx, sessions, idx, CachePolicy{Delete: remove, Budget: new(int64(3))}, time.Now())
		require.ErrorContains(t, err, "cannot determine cache budget")
		assert.Zero(t, out.OverBudget)
		assert.FileExists(t, next.payload)
		if remove {
			assert.Equal(t, int64(3), out.Selected)
			assert.Equal(t, int64(3), out.Removed)
			assert.NoFileExists(t, first.payload)
		} else {
			assert.Zero(t, out.Removed)
			assert.FileExists(t, first.payload)
		}
	}
}
