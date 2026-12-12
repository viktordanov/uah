package session

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Fixtures have no running shell. Hold the same session lease through
// registration, then release it so cleanup can inspect the fixture.
func prepareTestCache(sessionsDir, id, scratch, command string) error {
	use, err := beginCacheUse(sessionsDir, id, "")
	if err != nil {
		return err
	}
	defer use.close()

	return use.managed(id).PrepareGoCache(sessionsDir, id, scratch, command)
}

func TestPrepareGoCacheConcurrentAndLazy(t *testing.T) {
	t.Parallel()
	sessions := filepath.Join(t.TempDir(), "sessions")
	const id = "one"
	for _, scratch := range ScratchDirNames() {
		require.NoError(t, os.MkdirAll(filepath.Join(sessions, "operations", id, scratch), 0o700))
	}
	for _, command := range []string{"go build ./...", "sh run.sh", "echo $UAH_GO_CACHE_OLD", "echo ${UAH_GO_CACHE_LEGACY}"} {
		require.NoError(t, prepareTestCache(sessions, id, TempDirName, command))
	}
	assert.NoDirExists(t, GoCachePath(TempDir(sessions, id)))
	assert.NoFileExists(t, filepath.Join(sessions, id+cacheRecordSuffix))
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Go(func() {
			scratch := ScratchDirNames()[i%2]
			use, err := beginCacheUse(sessions, id, "")
			assert.NoError(t, err)
			defer use.close()
			assert.NoError(t, use.managed(id).PrepareGoCache(sessions, id, scratch, `GOCACHE="${UAH_GO_CACHE}" go test`))
		})
	}
	wg.Wait()
	dir, err := openCacheSessions(sessions)
	require.NoError(t, err)
	defer dir.Close()
	record, err := readCacheRecord(dir, id)
	require.NoError(t, err)
	require.Len(t, record.Caches, 2)
	assert.NotEqual(t, record.Caches[0].ID, record.Caches[1].ID)
	for _, entry := range record.Caches {
		path := GoCachePath(filepath.Join(sessions, "operations", id, entry.Scratch))
		data, err := os.ReadFile(filepath.Join(path, cacheIDFile))
		require.NoError(t, err)
		assert.Equal(t, entry.ID+"\n", string(data))
	}
}

func TestPrepareGoCacheRefusesAdoptionAndLinks(t *testing.T) {
	t.Parallel()
	for _, what := range []string{"existing directory", "indirect script", "sessions", "operations", "id", "scratch", "root", "cache", "manifest", "lease"} {
		t.Run(what, func(t *testing.T) {
			root, other := t.TempDir(), t.TempDir()
			sessions := filepath.Join(root, "sessions")
			const id = "one"
			temp := TempDir(sessions, id)
			dir := GoCachePath(temp)
			symlink := map[string]string{
				"sessions": sessions, "operations": filepath.Join(sessions, "operations"), "id": filepath.Dir(temp),
				"scratch": temp, "root": filepath.Dir(dir), "cache": dir,
				"manifest": filepath.Join(sessions, id+cacheRecordSuffix), "lease": filepath.Join(sessions, id+cacheLeaseSuffix),
			}[what]
			switch what {
			case "existing directory", "indirect script":
				require.NoError(t, os.MkdirAll(dir, 0o700))
				if what == "indirect script" {
					require.NoError(t, prepareTestCache(sessions, id, TempDirName, "sh run.sh"))
					cacheData(t, dir, "abc")
				}
			default:
				require.NoError(t, os.MkdirAll(filepath.Dir(symlink), 0o700))
				require.NoError(t, os.Symlink(other, symlink))
			}
			require.Error(t, prepareTestCache(sessions, id, TempDirName, cacheBuild))
			entries, err := os.ReadDir(other)
			require.NoError(t, err)
			assert.Empty(t, entries)
			assert.NoFileExists(t, filepath.Join(dir, cacheIDFile))
		})
	}
}

func TestPruneCachesGoActionAndExecutable(t *testing.T) {
	t.Parallel()
	f := cacheSession(t, t.TempDir(), "one", "", time.Hour)
	key := fmt.Sprintf("%x", sha256.Sum256([]byte("action")))
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte("program")))
	record := fmt.Sprintf("v1 %s %s %20d %20d\n", key, digest, 7, time.Now().UnixNano())
	action := filepath.Join(f.dir, key[:2], key+"-a")
	cacheWrite(t, action, record)
	program := filepath.Join(f.dir, digest[:2], digest+"-d", "hello")
	cacheWrite(t, program, "program")
	require.NoError(t, os.Chmod(program, 0o700))
	cacheWrite(t, filepath.Join(f.dir, "README"), "keep")
	cacheWrite(t, filepath.Join(f.dir, "trim.txt"), "keep")
	cacheWrite(t, filepath.Join(f.dir, "testexpire.txt"), "keep")
	assert.Equal(t, int64(3+175+7), f.deleteAll(t).Removed)
	assert.NoFileExists(t, action)
	assert.NoFileExists(t, program)
	assert.FileExists(t, filepath.Join(f.dir, "README"))
	assert.FileExists(t, filepath.Join(f.dir, "trim.txt"))
	assert.FileExists(t, filepath.Join(f.dir, "testexpire.txt"))
}

func TestPruneCachesFinalSwap(t *testing.T) {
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
	item := tree.targets[0]
	bucket, err := os.Open(filepath.Dir(f.payload))
	require.NoError(t, err)
	defer bucket.Close()
	file, err := os.Open(f.payload)
	require.NoError(t, err)
	defer file.Close()
	require.True(t, item.namedAt(bucket, item.key))
	require.NoError(t, os.Rename(f.payload, f.payload+".old"))
	cacheWrite(t, f.payload, "abc")
	assert.True(t, item.unchanged(file), "the old handle still looks valid")
	assert.False(t, item.namedAt(bucket, item.key), "the name no longer matches")
	require.Error(t, item.unlink(t.Context(), dir, tree.buffer, func() bool { return true }))
	assert.FileExists(t, f.payload)
}

func TestPruneCachesLastChecks(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"ancestor", "lock", "marker", "pin"} {
		t.Run(name, func(t *testing.T) {
			f := cacheSession(t, t.TempDir(), "one", "", time.Hour)
			sessions, idx := f.index(t)
			var out CachePrune
			require.NoError(t, out.discover(t.Context(), sessions, idx))
			require.Len(t, out.Caches, 1)
			item := out.Caches[0]
			locks, reason := idx.lockFamily(sessions, f.id)
			defer locks.close()
			require.Empty(t, reason)
			require.True(t, item.stillOwned(t.Context(), f.sessions, idx, &locks))
			dir, err := os.Open(f.dir)
			require.NoError(t, err)
			defer dir.Close()
			tree, err := inspectCache(t.Context(), dir, item.owner.Device, true)
			require.NoError(t, err)
			require.True(t, tree.intact(dir))
			switch name {
			case "ancestor":
				temp := TempDir(f.sessions, f.id)
				require.NoError(t, os.Rename(temp, temp+".old"))
				require.NoError(t, os.Symlink(temp+".old", temp))
			case "lock":
				path := filepath.Join(f.sessions, f.id+cacheLeaseSuffix)
				require.NoError(t, os.Rename(path, path+".old"))
				cacheWrite(t, path, "")
				// Even a coarse timestamp cannot hide a replaced lock.
				require.NoError(t, os.Chtimes(f.sessions, idx.stamp.modTime(), idx.stamp.modTime()))
			case "marker":
				cacheWrite(t, filepath.Join(f.dir, cacheIDFile), "changed")
			case "pin":
				cacheWrite(t, filepath.Join(f.dir, cachePin), "")
				stamp := tree.rootStamp.modTime().Add(time.Second)
				require.NoError(t, os.Chtimes(f.dir, stamp, stamp))
				n, err := tree.remove(t.Context(), dir, func() bool { return item.stillOwned(t.Context(), f.sessions, idx, &locks) })
				require.Error(t, err)
				assert.Zero(t, n)
				assert.FileExists(t, f.payload)
				return
			}
			assert.False(t, item.stillOwned(t.Context(), f.sessions, idx, &locks))
			assert.FileExists(t, f.payload)
		})
	}
}

func TestCacheLeaseThroughStateAlias(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"state", "sessions"} {
		t.Run(name, func(t *testing.T) {
			f := cacheSession(t, t.TempDir(), "one", "", time.Hour)
			alias := filepath.Join(t.TempDir(), "alias")
			if name == "state" {
				require.NoError(t, os.Symlink(f.state, alias))
			} else {
				require.NoError(t, os.Mkdir(alias, 0o700))
				require.NoError(t, os.Symlink(f.sessions, filepath.Join(alias, "sessions")))
			}
			sessions := filepath.Join(alias, "sessions")
			path := filepath.Join(f.sessions, f.id+cacheLeaseSuffix)
			before, err := os.Stat(path)
			require.NoError(t, err)
			use, err := beginCacheUse(sessions, f.id, "absent-parent")
			require.NoError(t, err)
			require.Len(t, use, 1)
			assert.Zero(t, f.deleteAll(t).Removed)
			use.close()
			after, err := os.Stat(path)
			require.NoError(t, err)
			assert.Equal(t, before.ModTime(), after.ModTime())
			assert.NoFileExists(t, filepath.Join(f.sessions, "absent-parent"+cacheLeaseSuffix))
			assert.Error(t, prepareTestCache(sessions, f.id, TempDirName, cacheBuild))
			out, err := PruneCaches(t.Context(), alias, CachePolicy{Delete: true, Budget: new(int64)})
			assert.Error(t, err)
			assert.Zero(t, out.Removed)
			assert.Equal(t, int64(3), f.deleteAll(t).Removed)
		})
	}
}

func TestCacheLeaseRequiresOriginalOpenFile(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"replaced", "closed", "only parent"} {
		t.Run(name, func(t *testing.T) {
			f := cacheSession(t, t.TempDir(), "one", "", time.Hour)
			path := filepath.Join(f.sessions, f.id+cacheLeaseSuffix)
			if name == "only parent" {
				cacheWrite(t, sidecarPath(f.sessions, "parent"), "{}")
				cacheWrite(t, path, "broken")
			}
			use, err := beginCacheUse(f.sessions, f.id, "parent")
			require.NoError(t, err)
			closeUse := sync.OnceFunc(use.close)
			defer closeUse()
			lease := use.managed(f.id)
			temp := TempDir(f.sessions, f.id)
			if name != "only parent" {
				require.Equal(t, f.dir, lease.Path(f.sessions, f.id, temp))
			}
			switch name {
			case "replaced":
				require.NoError(t, os.Rename(path, path+".saved"))
				cacheWrite(t, path, "")
			case "closed":
				closeUse()
			case "only parent":
				require.NotNil(t, use.managed("parent"))
				require.NoError(t, os.Truncate(path, 0))
			}
			assert.Empty(t, lease.Path(f.sessions, f.id, temp))
			for _, scratch := range ScratchDirNames() {
				assert.ErrorIs(t, lease.PrepareGoCache(f.sessions, f.id, scratch, cacheBuild), errNoCacheLease)
				err := lease.PrepareGoCache(f.sessions, f.id, scratch, "sh indirect.sh")
				if name == "only parent" {
					assert.NoError(t, err)
				} else {
					assert.ErrorIs(t, err, errNoCacheLease)
				}
			}
		})
	}
}

func TestPruneCachesExecutableHit(t *testing.T) {
	t.Parallel()
	f := cacheSession(t, t.TempDir(), "one", "", 48*time.Hour)
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte("binary")))
	dir := filepath.Join(f.dir, digest[:2], digest+"-d")
	program := filepath.Join(dir, "hello")
	cacheWrite(t, program, "binary")
	require.NoError(t, os.Chmod(program, 0o700))
	old := time.Now().Add(-48 * time.Hour)
	require.NoError(t, os.Chtimes(program, old, old))
	policy := CachePolicy{OlderThan: 24 * time.Hour, Delete: true}
	require.Zero(t, f.prune(t, policy).Removed)
	require.FileExists(t, program)
	require.NoError(t, os.Chtimes(dir, old, old))
	require.Equal(t, int64(9), f.prune(t, policy).Removed)
}

func TestPrepareGoCacheShellExpansions(t *testing.T) {
	t.Parallel()
	sessions := filepath.Join(t.TempDir(), "sessions")
	const id = "literal"
	dir := GoCachePath(TempDir(sessions, id))
	require.NoError(t, os.MkdirAll(dir, 0o700))
	var unavailable GoCacheLease
	for _, command := range []string{
		`git grep -F '$UAH_GO_CACHE'`,
		`printf '%s' '${UAH_GO_CACHE}'`,
		`echo \$UAH_GO_CACHE`,
		`echo "\${UAH_GO_CACHE}"`,
		`echo done # $UAH_GO_CACHE`,
		"cat <<'EOF'\n$UAH_GO_CACHE\nEOF\n",
		"cat <<\\EOF\n${UAH_GO_CACHE}\nEOF\n",
		`echo $UAH_GO_CACHE_OLD`,
		`echo ${UAH_GO_CACHE_OTHER}`,
		`echo '$UAH_GO_CACHE`,
	} {
		assert.NoError(t, unavailable.PrepareGoCache(sessions, id, TempDirName, command), command)
		assert.NoError(t, prepareTestCache(sessions, id, TempDirName, command), command)
	}
	assert.NoFileExists(t, filepath.Join(sessions, id+cacheRecordSuffix))
	for _, command := range []string{
		cacheBuild, `echo "$UAH_GO_CACHE"`, `echo ${UAH_GO_CACHE:-fallback}`,
		`dir="$(printf %s "$UAH_GO_CACHE")"`, `echo ${other:-$UAH_GO_CACHE}`,
		"cat <<EOF\n$UAH_GO_CACHE\nEOF\n",
		`echo '$UAH_GO_CACHE' "$UAH_GO_CACHE"`,
	} {
		assert.ErrorIs(t, unavailable.PrepareGoCache(sessions, id, TempDirName, command), errNoCacheLease, command)
		assert.ErrorContains(t, prepareTestCache(sessions, id, TempDirName, command), "ownership record", command)
	}
}
