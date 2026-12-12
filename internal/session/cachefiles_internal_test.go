package session

import (
	"context"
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

// Invalid content anywhere in a tree must protect even earlier valid files.
func TestPruneCachesChecksAllPayloadsBeforeRemoval(t *testing.T) {
	t.Parallel()
	f := cacheSession(t, t.TempDir(), "one", "", time.Hour)
	second := cacheData(t, f.dir, "def")
	require.Less(t, f.payload, second)
	cacheWrite(t, second, "xyz")
	report := f.deleteAll(t)
	assert.Zero(t, report.Selected)
	assert.Zero(t, report.Removed)
	assert.FileExists(t, f.payload)
	assert.FileExists(t, second)
}

// Change a later payload after the whole tree passed verification. Neither
// its inode, length nor modification time distinguishes the new contents.
func TestPruneCachesRechecksContentBeforeUnlink(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"data", "executable", "valid action"} {
		t.Run(kind, func(t *testing.T) {
			f := cacheSession(t, t.TempDir(), "one", "", time.Hour)
			key := fmt.Sprintf("%x", sha256.Sum256([]byte("def")))
			second := filepath.Join(f.dir, key[:2], key+"-d")
			before, after := "def", "xyz"
			switch kind {
			case "executable":
				second = filepath.Join(second, "program")
			case "valid action":
				action := strings.Repeat("f", 64)
				second = filepath.Join(f.dir, action[:2], action+"-a")
				// Changing just the timestamp leaves a valid v1 record for
				// the same key. Parsing it again alone would still pass.
				before = fmt.Sprintf("v1 %s %s %20d %20d\n", action, key, 3, 41)
				after = fmt.Sprintf("v1 %s %s %20d %20d\n", action, key, 3, 42)
			}
			require.Less(t, f.payload, second)
			cacheWrite(t, second, before)
			if kind == "executable" {
				require.NoError(t, os.Chmod(second, 0o700))
			}
			info, err := os.Stat(second)
			require.NoError(t, err)
			ctx := afterCacheUnlink{Context: t.Context(), first: f.payload}
			ctx.change = sync.OnceFunc(func() {
				cacheWrite(t, second, after)
				require.NoError(t, os.Chtimes(second, info.ModTime(), info.ModTime()))
				now, err := os.Stat(second)
				require.NoError(t, err)
				require.True(t, os.SameFile(info, now))
				require.Equal(t, info.Size(), now.Size())
				require.Equal(t, info.ModTime(), now.ModTime())
			})
			report, err := PruneCaches(ctx, f.state, CachePolicy{Delete: true, Budget: new(int64)})
			assert.Error(t, err)
			require.Len(t, report.Caches, 1)
			assert.Equal(t, "interrupted", report.Caches[0].Action)
			assert.Equal(t, 3+info.Size(), report.Selected)
			assert.Equal(t, int64(3), report.Removed)
			assert.Zero(t, report.OverBudget)
			assert.NoFileExists(t, f.payload)
			data, err := os.ReadFile(second)
			require.NoError(t, err)
			assert.Equal(t, after, string(data))
		})
	}
}

// Trigger a change at the first cancellation check after the last block
// fills the shared buffer. No timing assumptions or production hooks.
type afterCacheRead struct {
	context.Context

	buffer []byte
	change func()
}

func (ctx afterCacheRead) Err() error {
	if ctx.buffer[0] == 'z' {
		ctx.change()
	}

	return ctx.Context.Err()
}

func TestPruneCachesRechecksAfterLastHashBlock(t *testing.T) {
	t.Parallel()
	for _, change := range []string{"cancel", "cancel during authorization", "pin", "lease", "mode", "name", "bucket"} {
		t.Run(change, func(t *testing.T) {
			f := cacheSession(t, t.TempDir(), "one", "", time.Hour)
			require.NoError(t, os.Remove(f.payload))
			data := strings.Repeat("a", 64<<10) + "z"
			payload := cacheData(t, f.dir, data)
			sessions, idx := f.index(t)
			var out CachePrune
			require.NoError(t, out.discover(t.Context(), sessions, idx))
			require.Len(t, out.Caches, 1)
			item := out.Caches[0]
			locks, reason := idx.lockFamily(sessions, f.id)
			defer locks.close()
			require.Empty(t, reason)
			dir, err := os.Open(f.dir)
			require.NoError(t, err)
			defer dir.Close()
			tree, err := inspectCache(t.Context(), dir, item.owner.Device, true)
			require.NoError(t, err)
			require.Len(t, tree.targets, 1)
			clear(tree.buffer)

			base, cancel := context.WithCancel(t.Context())
			defer cancel()
			keep := payload
			ctx := afterCacheRead{Context: base, buffer: tree.buffer}
			ctx.change = sync.OnceFunc(func() {
				switch change {
				case "cancel":
					cancel()
				case "pin":
					cacheWrite(t, filepath.Join(f.dir, cachePin), "")
					require.NoError(t, os.Chtimes(f.dir, tree.rootStamp.modTime(), tree.rootStamp.modTime()))
				case "lease":
					path := filepath.Join(f.sessions, f.id+cacheLeaseSuffix)
					require.NoError(t, os.Rename(path, path+".saved"))
					cacheWrite(t, path, "")
					require.NoError(t, os.Chtimes(f.sessions, idx.stamp.modTime(), idx.stamp.modTime()))
				case "mode":
					require.NoError(t, os.Chmod(payload, 0o664))
				case "name":
					require.NoError(t, os.Rename(payload, payload+".saved"))
					cacheWrite(t, payload, data)
				case "bucket":
					bucket := filepath.Dir(payload)
					require.NoError(t, os.Rename(bucket, bucket+".saved"))
					keep = filepath.Join(bucket+".saved", filepath.Base(payload))
					require.NoError(t, os.Mkdir(bucket, 0o700))
					require.NoError(t, os.Chtimes(f.dir, tree.rootStamp.modTime(), tree.rootStamp.modTime()))
				}
			})
			n, err := tree.remove(ctx, dir, func() bool {
				if change == "cancel during authorization" {
					cancel()
				}

				return item.stillOwned(ctx, f.sessions, idx, &locks)
			})
			if strings.HasPrefix(change, "cancel") {
				assert.ErrorIs(t, err, context.Canceled)
			} else {
				assert.Error(t, err)
			}
			assert.Zero(t, n)
			assert.FileExists(t, keep)
		})
	}
}

func TestPruneCachesRetryAfterRemovingExecutable(t *testing.T) {
	t.Parallel()
	f, program := executableCache(t)
	later := cacheData(t, f.dir, "def")
	require.Less(t, program, later)
	old := time.Now().Add(-time.Hour)
	for _, path := range []string{program, filepath.Dir(program), later} {
		require.NoError(t, os.Chtimes(path, old, old))
	}
	policy := CachePolicy{Delete: true, OlderThan: 30 * time.Minute}
	base, cancel := context.WithCancel(t.Context())
	defer cancel()
	ctx := afterCacheUnlink{Context: base, first: program, change: cancel}
	interrupted, err := PruneCaches(ctx, f.state, policy)
	require.ErrorIs(t, err, context.Canceled)
	require.Equal(t, int64(3), interrupted.Removed)
	require.NoFileExists(t, program)
	require.FileExists(t, later)
	info, err := os.Stat(filepath.Dir(program))
	require.NoError(t, err)
	require.True(t, info.ModTime().After(old))
	preview := f.prune(t, CachePolicy{OlderThan: policy.OlderThan})
	assert.Equal(t, int64(3), preview.Selected)
	assert.Equal(t, int64(3), f.prune(t, policy).Removed)
	assert.NoFileExists(t, later)
	assert.DirExists(t, filepath.Dir(program))
}
