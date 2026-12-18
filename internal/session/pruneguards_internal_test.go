package session

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// Pause a real destructive pass between the two files of the oldest cache.
// A second pass previously skipped the busy cache, counted its remaining
// bytes against the budget, and deleted the newer cache unnecessarily.
func TestPruneCachesSerializesDeletion(t *testing.T) {
	if os.Getenv("UAH_TEST_CHECK_PRUNE_LOCK") == "1" {
		// The parent passed an independent, read-only handle as fd 3.
		require.ErrorIs(t, unix.Flock(3, unix.LOCK_EX|unix.LOCK_NB), unix.EWOULDBLOCK)
		return
	}
	t.Parallel()
	for _, name := range []string{"budget", "age"} {
		t.Run(name, func(t *testing.T) {
			cold := cacheSession(t, t.TempDir(), "oldest", "", 4*time.Hour)
			warm := cacheSession(t, cold.state, "warm", "", time.Hour)
			other := cacheData(t, cold.dir, "def")
			old := time.Now().Add(-4 * time.Hour)
			require.NoError(t, os.Chtimes(other, old, old))
			budget := int64(3)
			agePolicy := CachePolicy{Delete: true, OlderThan: 2 * time.Hour}
			budgetPolicy := CachePolicy{Delete: true, Budget: &budget}
			first := budgetPolicy
			if name == "age" {
				first = agePolicy
			}
			checked := false
			ctx := afterCacheUnlink{Context: t.Context(), first: min(cold.payload, other)}
			ctx.change = sync.OnceFunc(func() {
				checked = true
				if name == "budget" {
					dir, err := os.Open(cold.sessions)
					require.NoError(t, err)
					defer dir.Close()
					bin, err := os.Executable()
					require.NoError(t, err)
					cmd := exec.CommandContext(t.Context(), bin, "-test.run=^TestPruneCachesSerializesDeletion$")
					cmd.ExtraFiles = []*os.File{dir}
					cmd.Env = []string{"UAH_TEST_CHECK_PRUNE_LOCK=1", "GOMAXPROCS=2", "HOME=" + t.TempDir(), "TMPDIR=" + t.TempDir()}
					output, err := cmd.CombinedOutput()
					assert.NoError(t, err, "%s", output)
				}
				preview, err := PruneCaches(t.Context(), cold.state, CachePolicy{Budget: &budget})
				assert.ErrorContains(t, err, "retry")
				assert.True(t, preview.DryRun)
				assert.Empty(t, preview.Caches)
				for _, next := range []CachePolicy{budgetPolicy, agePolicy} {
					report, err := PruneCaches(t.Context(), cold.state, next)
					assert.ErrorContains(t, err, "another cache deletion")
					assert.Zero(t, report.Removed)
				}
				assert.FileExists(t, warm.payload)
			})
			report, err := PruneCaches(ctx, cold.state, first)
			require.NoError(t, err)
			require.True(t, checked)
			assert.Equal(t, int64(6), report.Removed)
			assert.FileExists(t, warm.payload)
			assert.Zero(t, cold.prune(t, budgetPolicy).Removed, "the next invocation can take the released lock")
		})
	}
}

// A process starting in parallel can briefly inherit the open file
// description before exec. A duplicate holds it alive without a timing race.
func TestPruneCachesReleasesSharedDescriptor(t *testing.T) {
	t.Parallel()
	f := cacheSession(t, t.TempDir(), "old", "", time.Hour)
	sessions, err := openPruneSessions(f.state)
	require.NoError(t, err)
	defer sessions.Close()
	require.NoError(t, lockCachePrune(sessions))
	dup, err := unix.FcntlInt(sessions.Fd(), unix.F_DUPFD_CLOEXEC, 0)
	require.NoError(t, err)
	defer unix.Close(dup)

	policy := CachePolicy{OlderThan: time.Minute}
	_, err = PruneCaches(t.Context(), f.state, policy)
	require.ErrorContains(t, err, "another cache deletion")
	closeCacheLock(sessions)
	report := f.prune(t, policy)
	require.Equal(t, int64(3), report.Selected)
	require.FileExists(t, f.payload)
}

func TestPruneCachesUnreadableMatchingMarker(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"unreadable", "unreadable record", "missing", "mismatch", "unreadable replacement"} {
		t.Run(name, func(t *testing.T) {
			f := cacheSession(t, t.TempDir(), "protected", "", time.Hour)
			eligible := cacheSession(t, f.state, "eligible", "", 2*time.Hour)
			marker := filepath.Join(f.dir, cacheIDFile)
			unmeasured := name == "unreadable" || name == "unreadable record"
			switch name {
			case "missing":
				require.NoError(t, os.Remove(marker))
			case "mismatch":
				cacheWrite(t, marker, "00000000-0000-4000-8000-000000000001\n")
			default:
				if os.Geteuid() == 0 {
					t.Skip("root bypasses file read permissions")
				}
				if name == "unreadable record" {
					marker = filepath.Join(f.sessions, f.id+cacheRecordSuffix)
				}
				if name == "unreadable replacement" {
					require.NoError(t, os.Rename(f.dir, f.dir+".saved"))
					cacheWrite(t, marker, "unknown")
				}
				require.NoError(t, os.Chmod(marker, 0))
				t.Cleanup(func() { require.NoError(t, os.Chmod(marker, 0o600)) })
			}
			for _, remove := range []bool{false, true} {
				report, err := PruneCaches(t.Context(), f.state, CachePolicy{Budget: new(int64), Delete: remove})
				if unmeasured {
					assert.ErrorContains(t, err, "cannot determine cache budget")
					assert.Zero(t, report.Removed)
					assert.FileExists(t, eligible.payload)
					assert.FileExists(t, f.payload)
					continue
				}
				require.NoError(t, err)
				assert.Equal(t, int64(3), report.Selected)
			}
			if name == "unreadable record" {
				preview, err := PruneCaches(t.Context(), f.state, CachePolicy{OlderThan: time.Minute})
				require.ErrorContains(t, err, "cannot verify unique ownership")
				assert.Zero(t, preview.Selected)
				require.NoError(t, os.Chmod(marker, 0o600))
				assert.Equal(t, int64(6), f.deleteAll(t).Removed)
			} else if unmeasured {
				preview := f.prune(t, CachePolicy{OlderThan: time.Minute})
				require.Len(t, preview.Caches, 2)
				for _, item := range preview.Caches {
					if item.Session == f.id {
						assert.Equal(t, skipCache, item.Action)
						assert.Equal(t, cacheUnmeasured, item.Reason)
						assert.True(t, item.Incomplete)
					}
				}
				require.NoError(t, os.Chmod(marker, 0o600))
				assert.Equal(t, int64(6), f.deleteAll(t).Removed, "the failed pass released its lock")
			}
		})
	}
}

func TestPruneCachesReportsIncompleteLegacyMeasurements(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root bypasses directory read permissions")
	}
	for _, name := range []string{"root", "subtree"} {
		t.Run(name, func(t *testing.T) {
			f := cacheSession(t, t.TempDir(), "one", "", time.Hour)
			legacy := filepath.Join(TempDir(f.sessions, f.id), goCacheName)
			cacheWrite(t, filepath.Join(legacy, "visible"), "abc")
			hidden := filepath.Join(legacy, "hidden")
			cacheWrite(t, filepath.Join(hidden, "keep"), "def")
			path := hidden
			if name == "root" {
				path = legacy
			}
			require.NoError(t, os.Chmod(path, 0))
			t.Cleanup(func() { require.NoError(t, os.Chmod(path, 0o700)) })
			report := f.deleteAll(t)
			require.Len(t, report.Caches, 2)
			assert.Equal(t, int64(3), report.Removed, "legacy bytes stay outside the managed budget")
			seen := false
			for _, item := range report.Caches {
				if item.Kind != "legacy" {
					continue
				}
				assert.Equal(t, skipCache, item.Action)
				seen = true
				assert.Contains(t, item.Reason, "incomplete")
				assert.True(t, item.LastUsed.IsZero())
				raw, err := json.Marshal(item)
				require.NoError(t, err)
				var fields map[string]any
				require.NoError(t, json.Unmarshal(raw, &fields))
				assert.Equal(t, true, fields["incomplete"])
				assert.NotContains(t, fields, "last_used")
			}
			require.True(t, seen)
			require.NoError(t, os.Chmod(path, 0o700))
			assert.FileExists(t, filepath.Join(hidden, "keep"))
			assert.FileExists(t, filepath.Join(legacy, "visible"))
		})
	}
}

// Detect the oldest family's exclusive lock during a live preview,
// without suspending a goroutine or relying on timing.
type duringCacheVerification struct {
	context.Context
	lease *os.File
	check func()
}

func (ctx duringCacheVerification) Err() error {
	fd := int(ctx.lease.Fd())
	switch err := unix.Flock(fd, unix.LOCK_SH|unix.LOCK_NB); err {
	case unix.EWOULDBLOCK:
		ctx.check()
	case nil:
		if err := unix.Flock(fd, unix.LOCK_UN); err != nil {
			return err
		}
	default:
		return err
	}

	return ctx.Context.Err()
}

func TestPruneCachesSerializesPreview(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"budget", "age"} {
		t.Run(name, func(t *testing.T) {
			cold := cacheSession(t, t.TempDir(), "oldest", "", 4*time.Hour)
			warm := cacheSession(t, cold.state, "warm", "", time.Hour)
			lease, err := os.Open(filepath.Join(cold.sessions, cold.id+cacheLeaseSuffix))
			require.NoError(t, err)
			defer lease.Close()
			before, err := os.Stat(cold.sessions)
			require.NoError(t, err)
			budget := CachePolicy{Budget: new(int64(3))}
			age := CachePolicy{OlderThan: 2 * time.Hour}
			first := budget
			if name == "age" {
				first = age
			}
			checked := false
			ctx := duringCacheVerification{Context: t.Context(), lease: lease}
			ctx.check = sync.OnceFunc(func() {
				checked = true
				for _, next := range []CachePolicy{age, budget} {
					for _, del := range []bool{false, true} {
						policy := next
						policy.Delete = del
						report, err := PruneCaches(t.Context(), cold.state, policy)
						assert.ErrorContains(t, err, "retry")
						assert.Empty(t, report.Caches, "no discovery on contention")
						assert.Zero(t, report.Removed)
						assert.Equal(t, !del, report.DryRun)
					}
				}
			})
			report, err := PruneCaches(ctx, cold.state, first)
			require.NoError(t, err)
			require.True(t, checked)
			require.True(t, report.DryRun)
			require.Equal(t, int64(3), report.Selected)
			require.Equal(t, "would delete", report.Caches[0].Action)
			assert.FileExists(t, cold.payload)
			assert.FileExists(t, warm.payload)
			after, err := os.Stat(cold.sessions)
			require.NoError(t, err)
			assert.True(t, before.ModTime().Equal(after.ModTime()))
			budget.Delete = true
			assert.Equal(t, int64(3), cold.prune(t, budget).Removed)
			assert.NoFileExists(t, cold.payload)
			assert.FileExists(t, warm.payload)
		})
	}
}
