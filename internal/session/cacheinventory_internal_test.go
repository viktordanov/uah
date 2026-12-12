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
				require.True(t, after.ModTime().Equal(idx.stamp))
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
