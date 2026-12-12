package session

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Touch or replace the executable's directory after all payloads passed
// verification. Neither the file's metadata nor its name needs to change.
func TestPruneCachesExecutableDirectoryDuringRemoval(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"hit", "restored mtime", "replacement", "new sibling", "directory pin", "bucket pin", "bucket replacement", "trim"} {
		t.Run(scenario, func(t *testing.T) {
			f := cacheSession(t, t.TempDir(), "one", "", time.Hour)
			digest := fmt.Sprintf("%x", sha256.Sum256([]byte("def")))
			bucket := filepath.Join(f.dir, digest[:2])
			dir := filepath.Join(bucket, digest+"-d")
			program := filepath.Join(dir, "program")
			require.Less(t, f.payload, program)
			cacheWrite(t, program, "def")
			require.NoError(t, os.Chmod(program, 0o700))
			old := time.Now().Add(-time.Hour)
			for _, path := range []string{program, dir, bucket} {
				require.NoError(t, os.Chtimes(path, old, old))
			}
			info, err := os.Stat(program)
			require.NoError(t, err)
			originalRoot, err := os.Stat(f.dir)
			require.NoError(t, err)
			ctx := afterCacheUnlink{Context: t.Context(), first: f.payload}
			ctx.change = sync.OnceFunc(func() {
				now := time.Now().Add(time.Minute)
				switch scenario {
				case "hit", "restored mtime":
					require.NoError(t, os.Chtimes(dir, now, now))
				case "replacement":
					require.NoError(t, os.Rename(dir, dir+".old"))
					require.NoError(t, os.Mkdir(dir, 0o700))
					require.NoError(t, os.Rename(filepath.Join(dir+".old", "program"), program))
				case "new sibling":
					cacheWrite(t, filepath.Join(dir, "notes"), "keep")
				case "directory pin":
					cacheWrite(t, filepath.Join(dir, cachePin), "")
				case "bucket pin":
					cacheWrite(t, filepath.Join(bucket, cachePin), "")
				case "bucket replacement":
					require.NoError(t, os.Rename(bucket, bucket+".old"))
					require.NoError(t, os.Mkdir(bucket, 0o700))
					require.NoError(t, os.Rename(filepath.Join(bucket+".old", filepath.Base(dir)), dir))
					require.NoError(t, os.Chtimes(f.dir, originalRoot.ModTime(), originalRoot.ModTime()))
				case "trim":
					require.NoError(t, os.Remove(program))
					return
				}
				if scenario != "hit" {
					require.NoError(t, os.Chtimes(dir, old, old))
				}
				require.NoError(t, os.Chtimes(bucket, old, old))
				after, err := os.Stat(program)
				require.NoError(t, err)
				require.True(t, os.SameFile(info, after))
				require.True(t, info.ModTime().Equal(after.ModTime()))
			})
			policy := CachePolicy{Delete: true, OlderThan: 30 * time.Minute, Budget: new(int64)}
			report, err := PruneCaches(ctx, f.state, policy)
			assert.Error(t, err)
			require.Len(t, report.Caches, 1)
			assert.Equal(t, "interrupted", report.Caches[0].Action)
			assert.Equal(t, int64(3), report.Removed)
			assert.Zero(t, report.OverBudget)
			assert.NoFileExists(t, f.payload)
			if scenario != "trim" {
				assert.FileExists(t, program)
			}
			if scenario == "hit" {
				assert.Zero(t, f.prune(t, policy).Removed)
				assert.FileExists(t, program)
				require.NoError(t, os.Chtimes(dir, old, old))
				assert.Equal(t, int64(3), f.prune(t, policy).Removed)
			}
		})
	}
}

func TestPruneCachesHitAfterExecutableHash(t *testing.T) {
	t.Parallel()
	f, program := executableCache(t)
	root, err := os.Open(f.dir)
	require.NoError(t, err)
	defer root.Close()
	info, err := root.Stat()
	require.NoError(t, err)
	tree, err := inspectCache(t.Context(), root, diskID(info).device, true)
	require.NoError(t, err)
	require.Len(t, tree.targets, 1)
	require.True(t, tree.pathsCurrent(t.Context(), root))
	var touched bool
	n, err := tree.remove(t.Context(), root, func() bool {
		touched = true
		now := time.Now().Add(time.Minute)
		require.NoError(t, os.Chtimes(filepath.Dir(program), now, now))
		return true
	})
	require.True(t, touched)
	assert.False(t, tree.pathsCurrent(t.Context(), root))
	assert.Error(t, err)
	assert.Zero(t, n)
	assert.FileExists(t, program)
}

func TestPruneCachesMixedEntriesInOneBucket(t *testing.T) {
	t.Parallel()
	f, program := executableCache(t)
	for i := range 5 {
		cachedAction(t, program, i)
	}
	report := f.deleteAll(t)
	assert.Equal(t, int64(3+5*175), report.Removed)
	assert.NoFileExists(t, program)
	assert.DirExists(t, filepath.Dir(program))
	assert.Zero(t, f.deleteAll(t).Removed)
}

func TestPruneCachesChangedDuringRepeatedActions(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"replace sidecar", "bucket pin", "touch program", "touch lease", "change history"} {
		t.Run(name, func(t *testing.T) {
			f, program := executableCache(t)
			first, second := cachedAction(t, program, 0), cachedAction(t, program, 1)
			require.Less(t, first, second)
			require.Less(t, second, program)
			ctx := afterCacheUnlink{Context: t.Context(), first: first}
			ctx.change = sync.OnceFunc(func() {
				switch name {
				case "replace sidecar":
					path := sidecarPath(f.sessions, f.id)
					before, err := os.Stat(path)
					require.NoError(t, err)
					require.NoError(t, updateSidecar(f.sessions, f.id, func(sc *Sidecar) bool {
						sc.LastActivity = time.Now()
						return true
					}))
					after, err := os.Stat(path)
					require.NoError(t, err)
					require.False(t, os.SameFile(before, after))
				case "bucket pin":
					cacheWrite(t, filepath.Join(filepath.Dir(first), cachePin), "")
				case "touch program":
					now := time.Now().Add(time.Hour)
					require.NoError(t, os.Chtimes(filepath.Dir(program), now, now))
				case "touch lease":
					now := time.Now().Add(time.Hour)
					require.NoError(t, os.Chtimes(filepath.Join(f.sessions, f.id+cacheLeaseSuffix), now, now))
				case "change history":
					cacheWrite(t, filepath.Join(f.sessions, f.id+sessionFileSuffix), "{}\n{}\n")
				}
			})
			report, err := PruneCaches(ctx, f.state, CachePolicy{Delete: true, Budget: new(int64)})
			require.Error(t, err)
			assert.NoFileExists(t, first)
			assert.FileExists(t, program)
			if name == "touch program" {
				assert.Equal(t, int64(350), report.Removed)
			} else {
				assert.Equal(t, int64(175), report.Removed)
				assert.FileExists(t, second)
			}
		})
	}
}

func cachedAction(t *testing.T, program string, n int) string {
	t.Helper()
	bucket := filepath.Dir(filepath.Dir(program))
	prefix := filepath.Base(bucket)
	digest := strings.TrimSuffix(filepath.Base(filepath.Dir(program)), "-d")
	key := fmt.Sprintf("%s%062x", prefix, n)
	record := fmt.Sprintf("v1 %s %s %20d %20d\n", key, digest, 3, 2000)
	path := filepath.Join(bucket, key+"-a")
	cacheWrite(t, path, record)

	return path
}
