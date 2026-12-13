package session

import (
	"encoding/json/v2"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPruneCachesNewRegistrationDuringPass(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"first cache", "review cache", "under budget", "preview", "staged"} {
		t.Run(name, func(t *testing.T) {
			f := cacheSession(t, t.TempDir(), "one", "", time.Hour)
			require.NoError(t, os.MkdirAll(ReviewTempDir(f.sessions, f.id), 0o700))
			var publish func()
			if name == "staged" {
				store, err := openCacheSessions(f.sessions)
				require.NoError(t, err)
				defer store.Close()
				record, err := readCacheRecord(store, f.id)
				require.NoError(t, err)
				parent, err := cacheParent(store, f.id, ReviewTempDirName, true)
				require.NoError(t, err)
				defer parent.Close()
				stage, err := record.stage(store, parent, ReviewTempDirName)
				require.NoError(t, err)
				publish = func() { require.NoError(t, publishCache(int(parent.Fd()), stage)) }
			}
			sessions, idx := f.index(t)
			require.NoError(t, lockCachePrune(sessions))
			var out CachePrune
			require.NoError(t, out.discover(t.Context(), sessions, idx))
			require.Equal(t, int64(3), out.Managed)
			var added string
			change := sync.OnceFunc(func() {
				if name == "first cache" {
					added = cacheSession(t, f.state, "late", "", 0).payload
					return
				}
				if publish != nil {
					publish()
				} else {
					require.NoError(t, prepareTestCache(f.sessions, f.id, ReviewTempDirName, cacheBuild))
				}
				added = cacheData(t, GoCachePath(ReviewTempDir(f.sessions, f.id)), "review")
			})
			plan := CachePolicy{Delete: name != "preview", Budget: new(int64)}
			ctx := t.Context()
			if name == "under budget" || name == "staged" {
				*plan.Budget = 4
				change()
			} else {
				ctx = afterCacheSelection{Context: ctx, report: &out, change: change}
			}
			err := out.apply(ctx, sessions, idx, plan, time.Now())
			assert.ErrorContains(t, err, "cannot determine cache budget")
			assert.Zero(t, out.OverBudget)
			assert.FileExists(t, added)
			if name == "first cache" || name == "review cache" {
				assert.Equal(t, int64(3), out.Removed)
			} else {
				assert.Zero(t, out.Removed)
				assert.FileExists(t, f.payload)
			}
		})
	}
}

func TestPruneCachesInPlaceRegistrationChange(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"directory", "uuid", "invalid then valid", "during verification", "preview"} {
		t.Run(name, func(t *testing.T) {
			f := cacheSession(t, t.TempDir(), "one", "", 4*time.Hour)
			other := cacheSession(t, f.state, "other", "", time.Hour)
			path := filepath.Join(f.sessions, other.id+cacheRecordSuffix)
			if name == "invalid then valid" {
				cacheWrite(t, path, "{}")
			}
			sessions, idx := f.index(t)
			require.NoError(t, lockCachePrune(sessions))
			var out CachePrune
			require.NoError(t, out.discover(t.Context(), sessions, idx))
			first, err := readCacheRecord(sessions, f.id)
			require.NoError(t, err)
			claim := first
			if name != "invalid then valid" {
				claim, err = readCacheRecord(sessions, other.id)
				require.NoError(t, err)
				if name == "directory" {
					claim.Caches[0].Device = first.Caches[0].Device
					claim.Caches[0].Inode = first.Caches[0].Inode
				} else {
					claim.Caches[0].ID = first.Caches[0].ID
				}
			}
			claim.SessionID = other.id
			data, err := json.Marshal(claim)
			require.NoError(t, err)
			change := sync.OnceFunc(func() {
				before, err := os.Stat(path)
				require.NoError(t, err)
				cacheWrite(t, path, string(data)+"\n")
				require.NoError(t, os.Chtimes(path, before.ModTime(), before.ModTime()))
				after, err := sessions.Stat()
				require.NoError(t, err)
				require.True(t, after.ModTime().Equal(idx.stamp.modTime()))
			})
			ctx := t.Context()
			if name == "during verification" {
				lease, err := os.Open(filepath.Join(f.sessions, f.id+cacheLeaseSuffix))
				require.NoError(t, err)
				defer lease.Close()
				ctx = duringCacheVerification{Context: ctx, lease: lease, check: change}
			} else {
				change()
			}
			err = out.apply(ctx, sessions, idx, CachePolicy{Delete: name != "preview", OlderThan: 2 * time.Hour}, time.Now())
			require.NoError(t, err)
			assert.Zero(t, out.Selected)
			assert.Zero(t, out.Removed)
			assert.FileExists(t, f.payload)
			assert.FileExists(t, other.payload)
		})
	}
}

func TestPruneCachesUnreadableCompetingClaim(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root bypasses file read permissions")
	}
	for _, scenario := range []string{"same key", "same directory"} {
		t.Run(scenario, func(t *testing.T) {
			f := cacheSession(t, t.TempDir(), "one", "", time.Hour)
			store, err := openCacheSessions(f.sessions)
			require.NoError(t, err)
			defer store.Close()
			claim, err := readCacheRecord(store, f.id)
			require.NoError(t, err)
			claim.SessionID = "hidden"
			if scenario == "same key" {
				claim.Caches[0].Inode++
			} else {
				claim.Caches[0].ID = "00000000-0000-4000-8000-000000000001"
			}
			require.True(t, claim.valid(claim.SessionID))
			require.NoError(t, saveCacheRecord(store, claim))
			path := filepath.Join(f.sessions, claim.SessionID+cacheRecordSuffix)
			require.NoDirExists(t, filepath.Join(f.sessions, "operations", claim.SessionID))
			require.NoError(t, os.Chmod(path, 0))
			t.Cleanup(func() { require.NoError(t, os.Chmod(path, 0o600)) })
			for _, del := range []bool{false, true} {
				for _, p := range []CachePolicy{{Delete: del, OlderThan: time.Minute}, {Delete: del, Budget: new(int64)}} {
					out, err := PruneCaches(t.Context(), f.state, p)
					assert.ErrorContains(t, err, "hidden.caches.json")
					assert.Zero(t, out.Selected)
					assert.Zero(t, out.Removed)
					assert.FileExists(t, f.payload)
				}
			}
			require.NoError(t, os.Chmod(path, 0o600))
			assert.Zero(t, f.deleteAll(t).Removed, "the now readable competing claim still prevents cleanup")
			cacheWrite(t, path, "{}")
			assert.Equal(t, int64(3), f.deleteAll(t).Removed, "a malformed record makes no claim")
		})
	}
}

func TestPruneCachesSidecarWriteDuringRemoval(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"unrelated", "owner", "new child", "child lock", "new claim"} {
		t.Run(scenario, func(t *testing.T) {
			f := cacheSession(t, t.TempDir(), "one", "", time.Hour)
			next := cacheData(t, f.dir, "def")
			first, second := min(f.payload, next), max(f.payload, next)
			require.NoError(t, writeSidecar(f.sessions, "other", Sidecar{Source: SourceRun}))
			if scenario == "child lock" {
				cacheSession(t, f.state, "child", f.id, -time.Hour)
			}
			ctx := afterCacheUnlink{Context: t.Context(), first: first}
			ctx.change = sync.OnceFunc(func() {
				switch scenario {
				case "child lock":
					path := filepath.Join(f.sessions, "child.lock")
					require.NoError(t, os.Rename(path, path+".old"))
					cacheWrite(t, path, "")
				case "new claim":
					dir, err := openCacheSessions(f.sessions)
					require.NoError(t, err)
					defer dir.Close()
					record, err := readCacheRecord(dir, f.id)
					require.NoError(t, err)
					record.SessionID = "other"
					require.NoError(t, saveCacheRecord(dir, record))
				default:
					id := "other"
					if scenario == "owner" {
						id = f.id
					}
					require.NoError(t, updateSidecar(f.sessions, id, func(sc *Sidecar) bool {
						sc.LastActivity = time.Now()
						if scenario == "new child" {
							sc.Parent = f.id
						}
						return true
					}))
				}
			})
			report, err := PruneCaches(ctx, f.state, CachePolicy{Delete: true, Budget: new(int64)})
			if scenario == "unrelated" {
				require.NoError(t, err)
				assert.Equal(t, int64(6), report.Removed)
				assert.NoFileExists(t, second)
			} else {
				require.Error(t, err)
				assert.Equal(t, int64(3), report.Removed)
				assert.FileExists(t, second)
			}
		})
	}
}

func TestPruneCachesUnrelatedWriteBeforeSelection(t *testing.T) {
	t.Parallel()
	f := cacheSession(t, t.TempDir(), "one", "", time.Hour)
	sessions, idx := f.index(t)
	require.NoError(t, lockCachePrune(sessions))
	var out CachePrune
	require.NoError(t, out.discover(t.Context(), sessions, idx))
	require.NoError(t, updateSidecar(f.sessions, "other", func(sc *Sidecar) bool { sc.LastActivity = time.Now(); return true }))
	require.NoError(t, out.apply(t.Context(), sessions, idx, CachePolicy{OlderThan: time.Minute}, time.Now()))
	assert.Equal(t, int64(3), out.Selected)
	assert.FileExists(t, f.payload)
}

// Preserve the path, size, mtime and directory stamp. Replacing the
// file by rename would exercise the directory-change path instead.
func rewriteCacheMetadata(t *testing.T, path, body string) {
	t.Helper()
	dir, err := os.Open(filepath.Dir(path))
	require.NoError(t, err)
	defer dir.Close()
	store, err := fileStamp(dir)
	require.NoError(t, err)
	before, err := os.Stat(path)
	require.NoError(t, err)
	require.Equal(t, before.Size(), int64(len(body)))
	cacheWrite(t, path, body)
	require.NoError(t, os.Chtimes(path, before.ModTime(), before.ModTime()))
	after, err := os.Stat(path)
	require.NoError(t, err)
	require.True(t, os.SameFile(before, after))
	require.Equal(t, before.ModTime(), after.ModTime())
	now, err := fileStamp(dir)
	require.NoError(t, err)
	require.Equal(t, store, now)
}

func TestPruneCachesInPlaceClaimDuringRemoval(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"uuid", "directory", "invalid then valid"} {
		t.Run(name, func(t *testing.T) {
			f := cacheSession(t, t.TempDir(), "one", "", time.Hour)
			next := cacheData(t, f.dir, "def")
			require.Less(t, f.payload, next)
			store, err := openCacheSessions(f.sessions)
			require.NoError(t, err)
			defer store.Close()
			record, err := readCacheRecord(store, f.id)
			require.NoError(t, err)
			owner := record.Caches[0]
			record.SessionID = "hidden"
			record.Caches[0].ID = "00000000-0000-4000-8000-000000000001"
			record.Caches[0].Inode ^= 1
			require.True(t, record.valid(record.SessionID))
			before, err := json.Marshal(record)
			require.NoError(t, err)
			if name == "directory" {
				record.Caches[0].Inode = owner.Inode
			} else {
				record.Caches[0].ID = owner.ID
			}
			require.True(t, record.valid(record.SessionID))
			claim, err := json.Marshal(record)
			require.NoError(t, err)
			if name == "invalid then valid" {
				before[0] = '!'
			}
			path := filepath.Join(f.sessions, record.SessionID+cacheRecordSuffix)
			cacheWrite(t, path, string(before))
			ctx := afterCacheUnlink{Context: t.Context(), first: f.payload, change: sync.OnceFunc(func() {
				rewriteCacheMetadata(t, path, string(claim))
			})}
			policy := CachePolicy{Delete: true, Budget: new(int64)}
			if name == "directory" {
				old := time.Now().Add(-time.Hour)
				require.NoError(t, os.Chtimes(next, old, old))
				policy = CachePolicy{Delete: true, OlderThan: time.Minute}
			}
			report, err := PruneCaches(ctx, f.state, policy)
			require.Error(t, err)
			require.Len(t, report.Caches, 1)
			assert.Equal(t, "interrupted", report.Caches[0].Action)
			assert.Equal(t, int64(3), report.Removed)
			assert.Zero(t, report.OverBudget)
			assert.NoFileExists(t, f.payload)
			assert.FileExists(t, next)
			assert.Zero(t, f.deleteAll(t).Removed, "the competing claim stays protective on retry")
		})
	}
}
