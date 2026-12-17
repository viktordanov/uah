package session

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah-core/run/harness"
)

const cacheBuild = `GOCACHE="$UAH_GO_CACHE" go build ./...`

type cacheFixture struct {
	state, sessions, id, dir, payload string
}

func cacheWrite(t *testing.T, path, text string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, []byte(text), 0o600))
}

func cacheData(t *testing.T, dir, text string) string {
	t.Helper()
	key := fmt.Sprintf("%x", sha256.Sum256([]byte(text)))
	out := filepath.Join(dir, key[:2], key+"-d")
	cacheWrite(t, out, text)
	return out
}

func cacheSession(t *testing.T, state, id, parent string, age time.Duration) cacheFixture {
	t.Helper()
	old := time.Now().Add(-age)
	sessions := filepath.Join(state, "sessions")
	dir := GoCachePath(TempDir(sessions, id))
	require.NoError(t, os.MkdirAll(TempDir(sessions, id), 0o700))
	require.NoError(t, writeSidecar(sessions, id, Sidecar{Source: SourceRun, Parent: parent, Created: old, LastActivity: old}))
	cacheWrite(t, filepath.Join(sessions, id+sessionFileSuffix), "{}\n")
	unlock, err := harness.LockSession(state, id)
	require.NoError(t, err)
	unlock()
	require.NoError(t, prepareTestCache(sessions, id, TempDirName, cacheBuild))
	file := cacheData(t, dir, "abc")
	for _, path := range []string{
		file, filepath.Join(dir, cacheIDFile), filepath.Join(sessions, id+cacheLeaseSuffix),
		filepath.Join(sessions, id+".lock"), filepath.Join(sessions, id+sessionFileSuffix),
	} {
		require.NoError(t, os.Chtimes(path, old, old))
	}

	return cacheFixture{state, sessions, id, dir, file}
}

func (f cacheFixture) prune(t *testing.T, policy CachePolicy) CachePrune {
	t.Helper()
	out, err := PruneCaches(t.Context(), f.state, policy)
	require.NoError(t, err)

	return out
}

func (f cacheFixture) deleteAll(t *testing.T) CachePrune {
	t.Helper()
	var budget int64
	return f.prune(t, CachePolicy{Delete: true, Budget: &budget})
}

func (f cacheFixture) index(t *testing.T) (*os.File, cacheIndex) {
	t.Helper()
	sessions, err := openCacheSessions(f.sessions)
	require.NoError(t, err)
	t.Cleanup(func() { _ = sessions.Close() })
	idx, err := indexCaches(t.Context(), sessions)
	require.NoError(t, err)
	return sessions, idx
}

func TestPruneCachesAgeBudgetAndReuse(t *testing.T) {
	t.Parallel()
	state := t.TempDir()
	first := cacheSession(t, state, "oldest", "", 35*24*time.Hour)
	second := cacheSession(t, state, "cold", "", 28*24*time.Hour)
	third := cacheSession(t, state, "warm", "", 0)
	legacy := filepath.Join(TempDir(first.sessions, first.id), goCacheName, "other")
	cacheWrite(t, legacy, "legacy")
	unknown := filepath.Join(ReviewTempDir(first.sessions, first.id), "user-file")
	cacheWrite(t, unknown, "user")
	age := 14 * 24 * time.Hour
	budget := int64(6)
	preview := first.prune(t, CachePolicy{Budget: &budget})
	require.Len(t, preview.Caches, 4)
	assert.True(t, preview.DryRun)
	assert.Equal(t, int64(9), preview.Managed)
	assert.Equal(t, int64(3), preview.Selected)
	assert.Zero(t, preview.Removed)
	assert.Equal(t, first.id, preview.Caches[0].Session)
	assert.Equal(t, "would delete", preview.Caches[0].Action)
	assert.Equal(t, "within budget", preview.Caches[1].Reason)
	assert.FileExists(t, first.payload)
	preview = first.prune(t, CachePolicy{OlderThan: age})
	assert.Equal(t, int64(6), preview.Selected)
	budget = 0
	out := first.prune(t, CachePolicy{OlderThan: age, Budget: &budget, Delete: true})
	assert.False(t, out.DryRun)
	assert.Equal(t, int64(6), out.Removed)
	assert.Equal(t, int64(3), out.OverBudget, "too recent even when over budget")
	assert.NoFileExists(t, first.payload)
	assert.NoFileExists(t, second.payload)
	assert.FileExists(t, third.payload)
	assert.FileExists(t, legacy)
	assert.FileExists(t, unknown)
	assert.FileExists(t, filepath.Join(first.dir, cacheIDFile))
	assert.Zero(t, first.prune(t, CachePolicy{OlderThan: age, Delete: true}).Removed)
	require.NoError(t, prepareTestCache(first.sessions, first.id, TempDirName, cacheBuild))
	assert.Equal(t, first.payload, cacheData(t, first.dir, "abc"))
}

func TestPruneCachesConservative(t *testing.T) {
	t.Parallel()
	for _, name := range []string{
		"record gone", "record unknown field", "record alias", "marker gone", "unsafe marker", "marker hardlink", "copied marker", "shared record", "unsafe record",
		"missing lease", "missing runner lock", "linked runner lock", "missing sidecar", "missing history", "symlink", "hardlink", "file in bucket",
		"root file", "pin", "bad contents", "bad action", "linked root", "linked scratch", "unmanaged", "unsafe root",
	} {
		t.Run(name, func(t *testing.T) {
			f := cacheSession(t, t.TempDir(), "one", "", 24*time.Hour)
			manifest := filepath.Join(f.sessions, f.id+cacheRecordSuffix)
			marker := filepath.Join(f.dir, cacheIDFile)
			raw, err := os.ReadFile(manifest)
			require.NoError(t, err)
			other := t.TempDir()
			switch name {
			case "record gone":
				require.NoError(t, os.Remove(manifest))
			case "record unknown field":
				cacheWrite(t, manifest, strings.Replace(string(raw), "{", `{"pinned":true,`, 1))
			case "record alias":
				cacheWrite(t, manifest, strings.Replace(string(raw), "{", `{"Version":1,`, 1))
			case "marker gone":
				require.NoError(t, os.Remove(marker))
			case "unsafe marker":
				require.NoError(t, os.Chmod(marker, 0o666))
			case "marker hardlink":
				require.NoError(t, os.Link(marker, filepath.Join(other, "copy")))
			case "copied marker":
				require.NoError(t, os.Rename(f.dir, f.dir+".old"))
				id, err := os.ReadFile(filepath.Join(f.dir+".old", cacheIDFile))
				require.NoError(t, err)
				cacheWrite(t, marker, string(id))
				cacheData(t, f.dir, "abc")
			case "shared record":
				cacheWrite(t, filepath.Join(f.sessions, "other"+cacheRecordSuffix), strings.Replace(string(raw), `"one"`, `"other"`, 1))
			case "unsafe record":
				require.NoError(t, os.Chmod(manifest, 0o666))
			case "missing lease":
				require.NoError(t, os.Remove(filepath.Join(f.sessions, f.id+cacheLeaseSuffix)))
			case "missing runner lock":
				require.NoError(t, os.Remove(filepath.Join(f.sessions, f.id+".lock")))
			case "linked runner lock":
				require.NoError(t, os.Link(filepath.Join(f.sessions, f.id+".lock"), filepath.Join(other, "copy")))
			case "missing sidecar":
				require.NoError(t, os.Remove(sidecarPath(f.sessions, f.id)))
			case "missing history":
				require.NoError(t, os.Remove(filepath.Join(f.sessions, f.id+sessionFileSuffix)))
			case "symlink":
				require.NoError(t, os.Symlink(other, filepath.Join(f.dir, "ab")))
			case "hardlink":
				require.NoError(t, os.Link(f.payload, filepath.Join(other, "copy")))
			case "file in bucket":
				cacheWrite(t, filepath.Join(filepath.Dir(f.payload), "notes.txt"), "keep")
			case "root file":
				cacheWrite(t, filepath.Join(f.dir, "work"), "keep")
			case "pin":
				cacheWrite(t, filepath.Join(f.dir, cachePin), "")
			case "bad contents":
				cacheWrite(t, f.payload, "xyz")
			case "bad action":
				cacheWrite(t, strings.TrimSuffix(f.payload, "-d")+"-a", strings.Repeat("x", 175))
			case "linked root", "linked scratch":
				path := f.dir
				if name == "linked scratch" {
					path = TempDir(f.sessions, f.id)
				}
				require.NoError(t, os.Rename(path, filepath.Join(other, "moved")))
				require.NoError(t, os.Symlink(filepath.Join(other, "moved"), path))
			case "unmanaged":
				require.NoError(t, os.Remove(marker))
				require.NoError(t, os.Remove(manifest))
			case "unsafe root":
				require.NoError(t, os.Chmod(f.dir, 0o777))
			}
			out := f.deleteAll(t)
			assert.Zero(t, out.Removed)
			assert.FileExists(t, f.payload)
			for _, c := range out.Caches {
				assert.Equal(t, skipCache, c.Action)
				assert.NotEmpty(t, c.Reason)
			}
		})
	}
}

// No runner lock is held between turns. An idle child can still have
// a background job using its cache when a parent removal is requested.
func TestRemovalLocksExistingLeases(t *testing.T) {
	t.Parallel()
	state := t.TempDir()
	parent := cacheSession(t, state, "parent", "", time.Hour)
	child := cacheSession(t, state, "subagent-child", parent.id, time.Hour)
	plan, err := PlanRemoval(state, parent.id)
	require.NoError(t, err)
	require.Contains(t, plan.IDs, child.id)
	use, err := beginCacheUse(child.sessions, child.id, "")
	require.NoError(t, err)
	require.NotNil(t, use.managed(child.id))
	closeChild := sync.OnceFunc(use.close)
	defer closeChild()
	unlock, err := plan.Lock(false)
	if unlock != nil {
		unlock()
	}
	require.ErrorIs(t, err, harness.ErrSessionBusy)
	require.FileExists(t, child.payload)
	unlock, err = plan.Lock(true)
	require.NoError(t, err)
	unlock()
	closeChild()

	unlock, err = plan.Lock(false)
	require.NoError(t, err)
	defer unlock()
	for _, id := range plan.IDs {
		next, err := beginCacheUse(parent.sessions, id, "")
		next.close()
		require.ErrorIs(t, err, errCacheBusy)
	}
}

func TestPruneCachesInterruptedEmptyEntry(t *testing.T) {
	t.Parallel()
	f := cacheSession(t, t.TempDir(), "one", "", time.Hour)
	require.NoError(t, os.Remove(f.payload))
	empty := cacheData(t, f.dir, "")
	next := cacheData(t, f.dir, "5")
	require.Less(t, empty, next) // the walk orders entries by hash
	base, cancel := context.WithCancel(t.Context())
	defer cancel()
	ctx := afterCacheUnlink{Context: base, first: empty, change: cancel}
	var budget int64
	report, err := PruneCaches(ctx, f.state, CachePolicy{Delete: true, Budget: &budget})
	require.ErrorIs(t, err, context.Canceled)
	require.NoFileExists(t, empty)
	require.FileExists(t, next)
	require.Zero(t, report.Removed)
	require.Len(t, report.Caches, 1)
	require.Equal(t, "interrupted", report.Caches[0].Action)
	require.True(t, report.AttemptedDeletion())
	require.False(t, f.prune(t, CachePolicy{Budget: &budget}).AttemptedDeletion())
}

func TestPruneCachesBusyFamily(t *testing.T) {
	t.Parallel()
	f := cacheSession(t, t.TempDir(), "parent", "", 48*time.Hour)
	child := cacheSession(t, f.state, "child", f.id, 72*time.Hour)
	use, err := beginCacheUse(f.sessions, child.id, f.id)
	require.NoError(t, err)
	require.Len(t, use, 2)
	assert.Zero(t, f.deleteAll(t).Removed)
	use.close()
	for _, id := range []string{f.id, child.id} {
		unlock, err := harness.LockSession(f.state, id)
		require.NoError(t, err)
		assert.Zero(t, f.deleteAll(t).Removed)
		unlock()
	}
	sessions, idx := f.index(t)
	locks, reason := idx.lockFamily(sessions, f.id)
	require.Empty(t, reason)
	_, err = beginCacheUse(f.sessions, f.id, "")
	assert.ErrorIs(t, err, errCacheBusy)
	_, err = beginCacheUse(f.sessions, "new-child", f.id)
	assert.ErrorIs(t, err, errCacheBusy)
	assert.ErrorIs(t, prepareTestCache(f.sessions, f.id, TempDirName, cacheBuild), errCacheBusy)
	locks.close()
	assert.Equal(t, int64(6), f.deleteAll(t).Removed)
}

func TestPruneCachesRecheckBeforeDelete(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"reopen", "pin", "swap", "write", "remove ownership"} {
		t.Run(name, func(t *testing.T) {
			f := cacheSession(t, t.TempDir(), "one", "", 24*time.Hour)
			sessions, idx := f.index(t)
			var out CachePrune
			require.NoError(t, out.discover(t.Context(), sessions, idx))
			require.Len(t, out.Caches, 1)
			require.Empty(t, out.Caches[0].Reason)
			switch name {
			case "reopen":
				use, err := beginCacheUse(f.sessions, f.id, "")
				require.NoError(t, err)
				use.close()
			case "pin":
				cacheWrite(t, filepath.Join(f.dir, cachePin), "")
			case "swap":
				require.NoError(t, os.Rename(f.dir, f.dir+".old"))
				require.NoError(t, os.Symlink(f.dir+".old", f.dir))
			case "write":
				cacheData(t, f.dir, "new")
			case "remove ownership":
				require.NoError(t, os.Remove(filepath.Join(f.sessions, f.id+cacheRecordSuffix)))
			}
			var budget int64
			err := out.apply(t.Context(), sessions, idx, CachePolicy{Delete: true, Budget: &budget}, time.Now())
			if name == "reopen" || name == "pin" {
				require.NoError(t, err)
				assert.Equal(t, int64(3), out.OverBudget)
			} else {
				require.ErrorContains(t, err, "cannot determine cache budget")
				assert.Zero(t, out.OverBudget)
			}
			assert.Zero(t, out.Removed)
			assert.FileExists(t, f.payload)
		})
	}
}

func TestPruneCachesInterrupted(t *testing.T) {
	t.Parallel()
	f := cacheSession(t, t.TempDir(), "one", "", 24*time.Hour)
	cacheData(t, f.dir, "def")
	dir, err := os.Open(f.dir)
	require.NoError(t, err)
	defer dir.Close()
	info, err := dir.Stat()
	require.NoError(t, err)
	tree, err := inspectCache(t.Context(), dir, diskID(info).device, true)
	require.NoError(t, err)
	require.Len(t, tree.targets, 2)
	// Interrupt between individual unlinks. A new invocation must still
	// recognize ownership and finish the other entry.
	require.NoError(t, tree.targets[0].unlink(t.Context(), dir, tree.buffer, func() bool { return true }))
	tree.targets = tree.targets[1:]
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	n, err := tree.remove(ctx, dir, func() bool {
		t.Fatal("checked ownership after cancellation")

		return false
	})
	assert.ErrorIs(t, err, context.Canceled)
	assert.Zero(t, n)
	assert.Equal(t, int64(3), f.deleteAll(t).Removed)
	assert.FileExists(t, filepath.Join(f.dir, cacheIDFile))
}

func TestPruneCachesMissingAndInvalid(t *testing.T) {
	t.Parallel()
	root := filepath.Join(t.TempDir(), "missing")
	out, err := PruneCaches(t.Context(), root, CachePolicy{OlderThan: time.Hour, Delete: true})
	require.NoError(t, err)
	assert.Empty(t, out.Caches)
	_, err = os.Stat(root)
	assert.ErrorIs(t, err, fs.ErrNotExist)
	for _, policy := range []CachePolicy{{}, {OlderThan: -time.Hour}, {Budget: new(int64(-1))}} {
		_, err = PruneCaches(t.Context(), root, policy)
		assert.Error(t, err)
	}
}

// Change the fixture at the first cancellation check after a real unlink.
// This exercises the full scan without a sleep or a production test hook.
type afterCacheUnlink struct {
	context.Context

	first  string
	change func()
}

func (ctx afterCacheUnlink) Err() error {
	if _, err := os.Lstat(ctx.first); errors.Is(err, fs.ErrNotExist) {
		ctx.change()
	}

	return ctx.Context.Err()
}

func TestPruneCachesLostOwnershipDuringRemoval(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"root", "ancestor", "marker", "record", "lease", "pin"} {
		t.Run(name, func(t *testing.T) {
			f := cacheSession(t, t.TempDir(), "one", "", time.Hour)
			other := cacheData(t, f.dir, "def")
			first, second := min(f.payload, other), max(f.payload, other)
			ctx := afterCacheUnlink{Context: t.Context(), first: first}
			ctx.change = sync.OnceFunc(func() {
				switch name {
				case "root", "ancestor":
					path := f.dir
					if name == "ancestor" {
						path = TempDir(f.sessions, f.id)
					}
					require.NoError(t, os.Rename(path, path+".saved"))
					second = path + ".saved" + strings.TrimPrefix(second, path)
				case "marker", "record":
					path := filepath.Join(f.dir, cacheIDFile)
					if name == "record" {
						path = filepath.Join(f.sessions, f.id+cacheRecordSuffix)
					}
					info, err := os.Stat(path)
					require.NoError(t, err)
					cacheWrite(t, path, strings.Repeat("x", int(info.Size())))
					require.NoError(t, os.Chtimes(path, info.ModTime(), info.ModTime()))
				case "lease":
					info, err := os.Stat(f.sessions)
					require.NoError(t, err)
					lease := filepath.Join(f.sessions, f.id+cacheLeaseSuffix)
					require.NoError(t, os.Rename(lease, lease+".saved"))
					cacheWrite(t, lease, "")
					require.NoError(t, os.Chtimes(f.sessions, info.ModTime(), info.ModTime()))
				case "pin":
					info, err := os.Stat(f.dir)
					require.NoError(t, err)
					cacheWrite(t, filepath.Join(f.dir, cachePin), "")
					require.NoError(t, os.Chtimes(f.dir, info.ModTime(), info.ModTime()))
				}
			})
			out, err := PruneCaches(ctx, f.state, CachePolicy{Delete: true, Budget: new(int64)})
			require.Error(t, err)
			require.Len(t, out.Caches, 1)
			assert.Equal(t, "interrupted", out.Caches[0].Action)
			assert.Equal(t, int64(6), out.Selected)
			assert.Equal(t, int64(3), out.Removed)
			assert.Equal(t, out.Removed, out.Caches[0].Removed)
			assert.Zero(t, out.OverBudget, "ownership loss invalidates the total")
			assert.FileExists(t, second)
		})
	}
}

func TestPruneCachesLostPayloadDuringFinalRemoval(t *testing.T) {
	t.Parallel()
	f := cacheSession(t, t.TempDir(), "one", "", time.Hour)
	other := cacheData(t, f.dir, "def")
	first, second := min(f.payload, other), max(f.payload, other)
	ctx := afterCacheUnlink{Context: t.Context(), first: first}
	ctx.change = sync.OnceFunc(func() { require.NoError(t, os.Remove(second)) })
	out, err := PruneCaches(ctx, f.state, CachePolicy{Delete: true, Budget: new(int64)})
	require.Error(t, err)
	require.Len(t, out.Caches, 1)
	assert.Equal(t, "interrupted", out.Caches[0].Action)
	assert.Equal(t, int64(6), out.Selected)
	assert.Equal(t, int64(3), out.Removed)
	assert.Equal(t, out.Removed, out.Caches[0].Removed)
	assert.NoFileExists(t, first)
	assert.NoFileExists(t, second)
	assert.Zero(t, out.OverBudget, "an external trim invalidates the remaining total")
}
