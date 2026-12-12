package session

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// The exact fallback checks cancellation between names. Use that boundary
// to detect accidental store-wide scans without relying on elapsed time.
type cacheCheckCounter struct {
	context.Context
	checks int
}

func (c *cacheCheckCounter) Err() error {
	c.checks++

	return c.Context.Err()
}

func TestCacheWatchStableAndRefreshed(t *testing.T) {
	f := cacheSession(t, t.TempDir(), "one", "", time.Hour)
	const unrelated = 64
	for i := range unrelated {
		id := fmt.Sprintf("other-%d", i)
		cacheWrite(t, sidecarPath(f.sessions, id), `{"n":1}`)
		cacheWrite(t, filepath.Join(f.sessions, id+cacheRecordSuffix), "{}")
	}
	cacheWrite(t, sidecarPath(f.sessions, "two"), "{}")
	branch := sidecarPath(f.sessions, "leaf")
	cacheWrite(t, branch, `{"parent":"two"}`)
	sessions, idx := f.index(t)
	locks, reason := idx.lockFamily(sessions, f.id)
	t.Cleanup(locks.close)
	require.Empty(t, reason)
	check := func(ctx context.Context) bool {
		dir, err := openCacheSessions(f.sessions)
		require.NoError(t, err)
		defer dir.Close()

		return idx.locksCurrent(ctx, dir, f.id, &locks)
	}

	// Previews keep exact checks. The first unlink arms a watch and
	// repeats the full check before permitting any snapshot reuse.
	ctx := &cacheCheckCounter{Context: t.Context()}
	require.True(t, check(ctx))
	require.Greater(t, ctx.checks, 2*unrelated)
	require.Nil(t, locks.watch)
	locks.mayWatch = true
	ctx.checks = 0
	require.True(t, check(ctx))
	require.Greater(t, ctx.checks, 2*unrelated)
	watched := locks.watch != nil
	ctx.checks = 0
	require.True(t, check(ctx))
	t.Logf("watch=%t, cancellation checks after warmup=%d", watched, ctx.checks)
	if watched {
		require.Less(t, ctx.checks, unrelated)
	} else {
		require.Greater(t, ctx.checks, 2*unrelated)
	}
	stopped, cancel := context.WithCancel(t.Context())
	cancel()
	require.False(t, check(stopped))

	// A harmless update and a new name require a fresh snapshot. A
	// later in-place change in that snapshot must still block deletion.
	rewriteCacheMetadata(t, sidecarPath(f.sessions, "other-1"), `{"n":2}`)
	require.True(t, check(ctx))
	cacheWrite(t, sidecarPath(f.sessions, "new"), `{"parent":"two"}`)
	require.True(t, check(ctx))
	require.Contains(t, locks.checked.sidecars, "new")
	require.True(t, check(ctx))
	if watched {
		require.NotNil(t, locks.watch)
	}
	rewriteCacheMetadata(t, sidecarPath(f.sessions, "new"), `{"parent":"one"}`)
	require.False(t, check(ctx))
	require.FileExists(t, f.payload)
	locks.stopWatching()
	require.Nil(t, locks.watch)
}

func TestCacheWatchFallback(t *testing.T) {
	f := cacheSession(t, t.TempDir(), "one", "", time.Hour)
	record := filepath.Join(f.sessions, "other"+cacheRecordSuffix)
	cacheWrite(t, record, "{}")
	sessions, idx := f.index(t)
	stopped, cancel := context.WithCancel(t.Context())
	cancel()
	require.Nil(t, idx.startWatch(stopped, sessions))

	// A stale stamp during setup cannot authorize the first unlink,
	// even on a platform without a notification backend.
	rewriteCacheMetadata(t, record, "[]")
	locks, reason := idx.lockFamily(sessions, f.id)
	defer locks.close()
	require.Empty(t, reason)
	locks.mayWatch = true
	require.False(t, idx.locksCurrent(t.Context(), sessions, f.id, &locks))
	require.Nil(t, locks.watch)
	require.False(t, locks.mayWatch)
	require.FileExists(t, f.payload)
}

func BenchmarkCacheMetadata(b *testing.B) {
	root := b.TempDir()
	for i := range 1000 {
		path := sidecarPath(root, fmt.Sprintf("s-%d", i))
		require.NoError(b, os.WriteFile(path, []byte("{}"), 0o600))
	}
	sessions, err := os.Open(root)
	require.NoError(b, err)
	defer sessions.Close()
	idx, err := indexCaches(b.Context(), sessions)
	require.NoError(b, err)
	require.Len(b, idx.sidecars, 1000)
	for _, watch := range []bool{false, true} {
		b.Run(fmt.Sprintf("watch=%t", watch), func(b *testing.B) {
			l := cacheLocks{checked: idx, mayWatch: watch}
			defer l.close()
			require.True(b, idx.locksCurrent(b.Context(), sessions, "s-0", &l))
			if watch && l.watch == nil {
				b.Skip("exact fallback on this system")
			}
			for b.Loop() {
				if !idx.locksCurrent(b.Context(), sessions, "s-0", &l) {
					b.Fatal("metadata unexpectedly changed")
				}
			}
		})
	}
}
