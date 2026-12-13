package session

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The first check after the paths pass is at the start of remove.
// The next two precede the two hash blocks. The fourth follows the
// digest check. The fifth enters the retained-cache budget check.
// Gate a real trim on this sequence, without a sleep.
type duringFirstCacheFile struct {
	context.Context
	candidate *CacheItem
	remaining int
	change    func()
}

func (ctx *duringFirstCacheFile) Err() error {
	if ctx.candidate.Action == "would delete" && ctx.remaining > 0 {
		ctx.remaining--
		if ctx.remaining == 0 {
			ctx.change()
		}
	}

	return ctx.Context.Err()
}

func TestPruneCachesTrimBeforeFirstUnlink(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		check int
	}{
		{"after paths", 1}, {"second hash block", 3}, {"after hash", 4},
		{"active", 3}, {"earlier eviction", 4}, {"cancel during confirmation", 5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cold := cacheSession(t, t.TempDir(), "candidate", "", 3*time.Hour)
			require.NoError(t, os.Remove(cold.payload))
			const size = 64<<10 + 1
			cold.payload = cacheData(t, cold.dir, strings.Repeat("x", size))
			old := time.Now().Add(-3 * time.Hour)
			require.NoError(t, os.Chtimes(cold.payload, old, old))
			protected := cacheSession(t, cold.state, "protected", "", time.Hour)
			if tc.name == "active" {
				use, err := beginCacheUse(protected.sessions, protected.id, "")
				require.NoError(t, err)
				defer use.close()
			} else {
				cacheWrite(t, filepath.Join(protected.dir, cachePin), "")
			}
			var already int64
			if tc.name == "earlier eviction" {
				first := cacheSession(t, cold.state, "first", "", 5*time.Hour)
				t.Cleanup(func() { assert.NoFileExists(t, first.payload) })
				already = 3
			}
			sessions, idx := cold.index(t)
			require.NoError(t, lockCachePrune(sessions))
			var out CachePrune
			require.NoError(t, out.discover(t.Context(), sessions, idx))
			slices.SortFunc(out.Caches, func(a, b CacheItem) int { return a.LastUsed.Compare(b.LastUsed) })
			i := slices.IndexFunc(out.Caches, func(c CacheItem) bool { return c.Session == cold.id })
			require.GreaterOrEqual(t, i, 0)
			candidate := &out.Caches[i]
			require.Empty(t, candidate.Reason)
			require.Equal(t, int64(size), candidate.Bytes)
			base, cancel := context.WithCancel(t.Context())
			defer cancel()
			ctx := &duringFirstCacheFile{Context: base, candidate: candidate, remaining: tc.check}
			ctx.change = func() {
				assert.FileExists(t, cold.payload)
				if tc.name == "cancel during confirmation" {
					cancel()
					return
				}
				require.NoError(t, os.Truncate(protected.payload, 0))
			}
			policy := CachePolicy{Delete: true, Budget: new(int64(size))}
			err := out.apply(ctx, sessions, idx, policy, time.Now())
			require.Zero(t, ctx.remaining, "fixture did not reach the requested verification step")
			if tc.name == "cancel during confirmation" {
				require.ErrorIs(t, err, context.Canceled)
			} else {
				require.ErrorContains(t, err, "cannot determine cache budget")
			}
			assert.Equal(t, already, out.Selected)
			assert.Equal(t, already, out.Removed)
			assert.Zero(t, out.OverBudget)
			assert.Equal(t, skipCache, candidate.Action)
			assert.NotEmpty(t, candidate.Reason)
			assert.Zero(t, candidate.Removed)
			assert.FileExists(t, cold.payload)
			assert.FileExists(t, protected.payload)
		})
	}
}

// The first payload and cache root can both remain unchanged while
// another process trims a later output in a different bucket.
func TestPruneCachesTrimSelectedBeforeFirstUnlink(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"over limit alone", "retained bytes", "truncate later"} {
		t.Run(name, func(t *testing.T) {
			f := cacheSession(t, t.TempDir(), "one", "", time.Hour)
			later := cacheData(t, f.dir, "def")
			require.Less(t, f.payload, later)
			require.NotEqual(t, filepath.Dir(f.payload), filepath.Dir(later))
			limit := int64(3)
			if name == "retained bytes" {
				other := cacheSession(t, f.state, "pinned", "", time.Hour)
				cacheWrite(t, filepath.Join(other.dir, cachePin), "")
				limit += 3
			}
			sessions, idx := f.index(t)
			require.NoError(t, lockCachePrune(sessions))
			var out CachePrune
			require.NoError(t, out.discover(t.Context(), sessions, idx))
			i := slices.IndexFunc(out.Caches, func(c CacheItem) bool { return c.Session == f.id })
			require.GreaterOrEqual(t, i, 0)
			c := &out.Caches[i]
			require.Equal(t, int64(6), c.Bytes)
			// A single hash block reaches its digest check on step three.
			ctx := &duringFirstCacheFile{Context: t.Context(), candidate: c, remaining: 3}
			ctx.change = func() {
				require.FileExists(t, f.payload)
				if name == "truncate later" {
					require.NoError(t, os.Truncate(later, 0))
				} else {
					require.NoError(t, os.Remove(later))
				}
			}
			err := out.apply(ctx, sessions, idx, CachePolicy{Delete: true, Budget: &limit}, time.Now())
			require.Zero(t, ctx.remaining)
			assert.ErrorContains(t, err, "cannot determine cache budget")
			assert.Equal(t, skipCache, c.Action)
			assert.Zero(t, out.Selected)
			assert.Zero(t, out.Removed)
			assert.Zero(t, out.OverBudget)
			assert.FileExists(t, f.payload)
		})
	}
}
