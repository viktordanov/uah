package session

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"

	"github.com/viktordanov/uah-core/run/harness"
)

// A grandchild holds its own and its parent's lease, never the root's.
// The link in the middle must survive a queue larger than the disk report
// limit, even with the parent field last and no final newline.
func TestPruneCachesLargeFamilySidecar(t *testing.T) {
	t.Parallel()
	f := cacheSession(t, t.TempDir(), "root", "", 3*time.Hour)
	queue := strings.Repeat("x", diskRecordLimit+1)
	cacheWrite(t, sidecarPath(f.sessions, "middle"), `{"queued":["`+queue+`"],
 "source":"subagent","Par\u0065nt":"root"}`)
	require.NoError(t, writeSidecar(f.sessions, "grandchild", Sidecar{Source: SourceSubagent, Parent: "middle"}))
	require.NoError(t, writeSidecar(f.sessions, "sibling", Sidecar{Source: SourceSubagent, Parent: f.id}))
	use, err := beginCacheUse(f.sessions, "grandchild", "middle")
	require.NoError(t, err)
	require.Len(t, use, 2)
	preview := f.prune(t, CachePolicy{OlderThan: time.Hour})
	assert.Zero(t, preview.Selected)
	assert.Zero(t, f.deleteAll(t).Removed)
	assert.FileExists(t, f.payload)
	use.close()
	assert.Equal(t, int64(3), f.prune(t, CachePolicy{OlderThan: time.Hour, Delete: true}).Removed)
}

func TestPruneCachesLargeOwnerActivity(t *testing.T) {
	t.Parallel()
	f := cacheSession(t, t.TempDir(), "owner", "", 4*time.Hour)
	body := `{"held":["` + strings.Repeat("€", diskRecordLimit/3+1) + `"],"last_activity":"`
	write := func(when time.Time) {
		cacheWrite(t, sidecarPath(f.sessions, f.id), body+when.UTC().Format(time.RFC3339)+`"}`)
	}
	write(time.Now())
	policy := CachePolicy{Delete: true, OlderThan: time.Hour}
	assert.Zero(t, f.prune(t, policy).Removed)
	assert.FileExists(t, f.payload)
	write(time.Now().Add(-2 * time.Hour))
	assert.Equal(t, int64(3), f.prune(t, policy).Removed)
}

func TestPruneCachesUnverifiableFamily(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"malformed", "large malformed scalar", "bad timestamp", "null", "oversized parent", "wrong type", "invalid parent", "duplicate", "case alias", "trailing", "unreadable", "symlink", "hard link", "FIFO"} {
		t.Run(scenario, func(t *testing.T) {
			f := cacheSession(t, t.TempDir(), "one", "", time.Hour)
			require.NoError(t, writeSidecar(f.sessions, "leaf", Sidecar{Source: SourceSubagent, Parent: "hidden"}))
			use, err := beginCacheUse(f.sessions, "leaf", "hidden")
			require.NoError(t, err)
			defer use.close()
			path := sidecarPath(f.sessions, "hidden")
			const data = `{"parent":"one","queued":["private-queue"]}`
			switch scenario {
			case "malformed":
				cacheWrite(t, path, strings.TrimSuffix(data, "}"))
			case "large malformed scalar":
				cacheWrite(t, path, `{"parent":"one","queued":["`+strings.Repeat("x", 8192)+`\q"]}`)
			case "bad timestamp":
				cacheWrite(t, path, `{"parent":"one","last_activity":"not-a-time"}`)
			case "null":
				cacheWrite(t, path, "null")
			case "oversized parent":
				cacheWrite(t, path, `{"parent":"`+strings.Repeat("x", 8192)+`"}`)
			case "wrong type":
				cacheWrite(t, path, `{"parent":["one"]}`)
			case "invalid parent":
				cacheWrite(t, path, `{"parent":"../one"}`)
			case "duplicate":
				cacheWrite(t, path, `{"parent":"one","parent":"two"}`)
			case "case alias":
				cacheWrite(t, path, `{"parent":"one","Parent":"two"}`)
			case "trailing":
				cacheWrite(t, path, data+data)
			case "unreadable":
				if os.Geteuid() == 0 {
					t.Skip("root bypasses file read permissions")
				}
				cacheWrite(t, path, data)
				require.NoError(t, os.Chmod(path, 0))
				t.Cleanup(func() { require.NoError(t, os.Chmod(path, 0o600)) })
			case "symlink", "hard link":
				other := filepath.Join(t.TempDir(), "link-target")
				cacheWrite(t, other, data)
				if scenario == "symlink" {
					require.NoError(t, os.Symlink(other, path))
				} else {
					require.NoError(t, os.Link(other, path))
				}
			case "FIFO":
				require.NoError(t, unix.Mkfifo(path, 0o600))
			}
			for _, policy := range []CachePolicy{{OlderThan: time.Minute}, {Budget: new(int64), Delete: true}} {
				out, err := PruneCaches(t.Context(), f.state, policy)
				assert.ErrorContains(t, err, filepath.Base(path))
				if err != nil {
					assert.NotContains(t, err.Error(), "private-queue")
				}
				assert.Zero(t, out.Selected)
				assert.Zero(t, out.Removed)
				assert.FileExists(t, f.payload)
			}
		})
	}
}

func TestPruneCachesMissingFamilyLinks(t *testing.T) {
	t.Parallel()
	f := cacheSession(t, t.TempDir(), "root", "", time.Hour)
	orphan := cacheSession(t, f.state, "imported", "missing", time.Hour)
	cycle := cacheSession(t, f.state, "cycle", "cycle", time.Hour)
	legacy := cacheSession(t, f.state, "legacy", "", time.Hour)
	require.NoError(t, updateSidecar(f.sessions, legacy.id, func(sc *Sidecar) bool {
		sc.Source = SourceSubagent
		return true
	}))
	isolated := cacheSession(t, f.state, "isolated", "", time.Hour)
	require.NoError(t, os.Remove(sidecarPath(f.sessions, isolated.id)))
	require.NoError(t, writeSidecar(f.sessions, "leaf", Sidecar{Source: SourceSubagent, Parent: orphan.id}))
	use, err := beginCacheUse(f.sessions, "leaf", orphan.id)
	require.NoError(t, err)
	busy := f.deleteAll(t)
	assert.Zero(t, busy.Removed)
	assert.FileExists(t, f.payload)
	use.close()
	assert.Equal(t, int64(3), f.deleteAll(t).Removed)
	assert.NoFileExists(t, f.payload)
	assert.FileExists(t, orphan.payload)
	assert.FileExists(t, cycle.payload)
	assert.FileExists(t, legacy.payload)
	assert.FileExists(t, isolated.payload)
}

func TestPruneCachesChangedFamilyDuringRemoval(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"owner in place", "relative in place", "replace relative", "replace lock", "missing lock appears", "new child"} {
		t.Run(scenario, func(t *testing.T) {
			f := cacheSession(t, t.TempDir(), "root", "", time.Hour)
			second := cacheData(t, f.dir, "def")
			require.Less(t, f.payload, second)
			require.NoError(t, writeSidecar(f.sessions, "middle", Sidecar{Source: SourceSubagent, Parent: f.id}))
			lock := filepath.Join(f.sessions, "middle.lock")
			if scenario == "replace lock" {
				cacheWrite(t, lock, "")
			}
			before, err := os.Stat(f.sessions)
			require.NoError(t, err)
			ctx := afterCacheUnlink{Context: t.Context(), first: f.payload}
			ctx.change = sync.OnceFunc(func() {
				switch scenario {
				case "replace lock":
					require.NoError(t, os.Rename(lock, lock+".old"))
					cacheWrite(t, lock, "")
				case "missing lock appears":
					cacheWrite(t, lock, "")
				case "new child":
					require.NoError(t, writeSidecar(f.sessions, "child", Sidecar{Source: SourceSubagent, Parent: "middle"}))
				default:
					path := sidecarPath(f.sessions, "middle")
					if scenario == "owner in place" {
						path = sidecarPath(f.sessions, f.id)
					}
					st, err := os.Stat(path)
					require.NoError(t, err)
					if scenario == "replace relative" {
						require.NoError(t, os.Rename(path, path+".old"))
					}
					cacheWrite(t, path, `{"source":"run","last_activity":"2030-01-01T10:00:00Z"}`)
					require.NoError(t, os.Chtimes(path, st.ModTime(), st.ModTime()))
				}
				require.NoError(t, os.Chtimes(f.sessions, before.ModTime(), before.ModTime()))
			})
			report, err := PruneCaches(ctx, f.state, CachePolicy{Delete: true, Budget: new(int64)})
			assert.Error(t, err)
			assert.Equal(t, int64(3), report.Removed)
			assert.FileExists(t, second)
		})
	}
}

func TestPruneCachesReparentInPlace(t *testing.T) {
	t.Parallel()
	f := cacheSession(t, t.TempDir(), "root", "", time.Hour)
	require.NoError(t, writeSidecar(f.sessions, "middle", Sidecar{Source: SourceRun}))
	require.NoError(t, writeSidecar(f.sessions, "leaf", Sidecar{Source: SourceSubagent, Parent: "middle"}))
	use, err := beginCacheUse(f.sessions, "leaf", "middle")
	require.NoError(t, err)
	defer use.close()
	sessions, idx := f.index(t)
	require.NoError(t, lockCachePrune(sessions))
	var out CachePrune
	require.NoError(t, out.discover(t.Context(), sessions, idx))
	require.Empty(t, out.Caches[0].Reason)
	cacheWrite(t, sidecarPath(f.sessions, "middle"), `{"parent":"root"}`)
	require.NoError(t, out.apply(t.Context(), sessions, idx, CachePolicy{Delete: true, OlderThan: time.Minute}, time.Now()))
	assert.Zero(t, out.Removed)
	assert.FileExists(t, f.payload)
}

func TestPruneCachesOrphanLeaseWithoutSidecar(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"runner", "lease", "known child"} {
		t.Run(name, func(t *testing.T) {
			f := cacheSession(t, t.TempDir(), "one", "", time.Hour)
			const child = SubagentIDPrefix + "no-parent"
			var release func()
			switch name {
			case "runner":
				unlock, err := harness.LockSession(f.state, child)
				require.NoError(t, err)
				release = func() { unlock() }
			case "known child", "lease":
				parent := ""
				if name == "known child" {
					parent = "other"
					require.NoError(t, writeSidecar(f.sessions, parent, Sidecar{Source: SourceRun}))
					require.NoError(t, writeSidecar(f.sessions, child, Sidecar{Source: SourceSubagent, Parent: parent}))
				}
				use, err := beginCacheUse(f.sessions, child, parent)
				require.NoError(t, err)
				require.NotEmpty(t, use)
				release = use.close
			}
			release = sync.OnceFunc(release)
			defer release()
			if name != "known child" {
				assert.Zero(t, f.prune(t, CachePolicy{OlderThan: time.Minute}).Selected)
				assert.Zero(t, f.deleteAll(t).Removed)
				assert.FileExists(t, f.payload)
				release()
			}
			assert.Equal(t, int64(3), f.deleteAll(t).Removed)
		})
	}
}

func TestPruneCachesSidecarReadRace(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"cancel", "replace", "truncate"} {
		t.Run(name, func(t *testing.T) {
			f := cacheSession(t, t.TempDir(), "one", "", time.Hour)
			sessions, _ := f.index(t)
			path := sidecarPath(f.sessions, f.id)
			cacheWrite(t, path, `{"held":["`+strings.Repeat("z", 200)+`"], "parent":"ancestor"}`)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			changed := false
			guard := afterCacheRead{Context: ctx, buffer: make([]byte, 16), change: sync.OnceFunc(func() {
				changed = true
				switch name {
				case "cancel":
					cancel()
				case "replace":
					require.NoError(t, updateSidecar(f.sessions, f.id, func(sc *Sidecar) bool {
						sc.LastActivity = time.Now()
						return true
					}))
				case "truncate":
					require.NoError(t, os.Truncate(path, 16))
				}
			})}
			_, err := readCacheSidecar(guard, sessions, filepath.Base(path), guard.buffer)
			require.True(t, changed)
			require.Error(t, err)
			if name == "cancel" {
				assert.ErrorIs(t, err, context.Canceled)
			}
			assert.FileExists(t, f.payload)
		})
	}
}

func TestPruneCachesReparentDuringRemoval(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"join", "malformed", "unrelated", "new sidecar then join"} {
		t.Run(scenario, func(t *testing.T) {
			f, program := executableCache(t)
			first, second := cachedAction(t, program, 0), cachedAction(t, program, 1)
			require.Less(t, first, second)
			require.Less(t, second, program)
			idle, free := strings.Repeat("i", len(f.id)), strings.Repeat("f", len(f.id))
			for _, id := range []string{idle, free} {
				require.NoError(t, writeSidecar(f.sessions, id, Sidecar{Source: SourceRun}))
			}
			parent := sidecarPath(f.sessions, "middle")
			var use cacheUse
			defer func() { use.close() }()
			start := func() {
				cacheWrite(t, parent, `{"parent":"`+idle+`"}`)
				require.NoError(t, writeSidecar(f.sessions, "leaf", Sidecar{Source: SourceSubagent, Parent: "middle"}))
				var err error
				use, err = beginCacheUse(f.sessions, "leaf", "middle")
				require.NoError(t, err)
				require.Len(t, use, 2)
			}
			candidate := t.Context()
			trigger := first
			if scenario == "new sidecar then join" {
				candidate = afterCacheUnlink{Context: candidate, first: first, change: sync.OnceFunc(start)}
				trigger = second
			} else {
				start()
			}
			body := `{"parent":"` + f.id + `"}`
			switch scenario {
			case "malformed":
				body = body[:len(body)-1] + "]"
			case "unrelated":
				body = `{"parent":"` + free + `"}`
			}
			ctx := afterCacheUnlink{Context: candidate, first: trigger, change: sync.OnceFunc(func() {
				rewriteCacheMetadata(t, parent, body)
			})}
			report, err := PruneCaches(ctx, f.state, CachePolicy{Delete: true, Budget: new(int64)})
			if scenario == "unrelated" {
				require.NoError(t, err)
				assert.Equal(t, int64(353), report.Removed)
				assert.NoFileExists(t, program)
				return
			}
			require.Error(t, err)
			require.Len(t, report.Caches, 1)
			assert.Equal(t, "interrupted", report.Caches[0].Action)
			assert.Zero(t, report.OverBudget)
			assert.NoFileExists(t, first)
			assert.FileExists(t, program)
			if trigger == second {
				assert.Equal(t, int64(350), report.Removed)
				assert.NoFileExists(t, second)
			} else {
				assert.Equal(t, int64(175), report.Removed)
				assert.FileExists(t, second)
			}
		})
	}
}
