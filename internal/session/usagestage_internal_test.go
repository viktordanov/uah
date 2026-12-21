package session

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// Close the descriptors as the kernel would on process exit, without
// running usageFile.close. A crash can also interrupt a buffered write.
func abandonUsageStage(t *testing.T, path, id string, size int64) string {
	t.Helper()
	dir, err := os.Open(filepath.Dir(path))
	require.NoError(t, err)
	defer dir.Close()
	f := usageFile{dir: dir, name: filepath.Base(path)}
	require.NoError(t, f.open())
	b := usageBuffers{reader: bufio.NewReader(nil), writer: bufio.NewWriter(nil)}
	require.NoError(t, f.scan(t.Context(), &b, usageJournal{id: id}, true))
	require.NotNil(t, f.temp)
	if size >= 0 {
		require.NoError(t, f.temp.Truncate(size))
	}
	require.NoError(t, f.temp.Close())
	require.NoError(t, f.source.Close())
	return f.temp.Name()
}

func TestUsagePruneAbandonedStage(t *testing.T) {
	t.Parallel()
	for _, size := range []int64{0, 17, int64(len(usageEvent("")) - 3), -1} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			state, history, events := usageFixture(t)
			a := abandonUsageStage(t, history, "example", size)
			b := abandonUsageStage(t, events, "", size)
			r, err := PruneUsage(t.Context(), state, UsagePolicy{})
			require.NoError(t, err)
			require.Equal(t, int64(2*len(usageExtras)), r.Selected)
			require.FileExists(t, a)
			require.FileExists(t, b)
			r, err = PruneUsage(t.Context(), state, UsagePolicy{Delete: true})
			require.NoError(t, err)
			require.Equal(t, int64(2*len(usageExtras)), r.Removed)
			require.NoFileExists(t, a)
			require.NoFileExists(t, b)
			checkUsageFile(t, history, usageHistory(""))
			checkUsageFile(t, events, usageEvent(""))
		})
	}
}

func TestUsageAbandonedStageBelongsToSession(t *testing.T) {
	t.Parallel()
	state, history, _ := usageFixture(t)
	abandoned := abandonUsageStage(t, history, "example", -1)
	plan, err := PlanRemoval(state, "example")
	require.NoError(t, err)
	require.Contains(t, plan.Paths, abandoned)
}

func TestUsagePruneRejectsForeignStage(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"wrong prefix", "symlink", "hard link", "public", "too long", "no eligible usage", "invalid original"} {
		t.Run(kind, func(t *testing.T) {
			state, history, events := usageFixture(t)
			path := usageStageName(history)
			other := filepath.Join(state, "foreign")
			cacheWrite(t, other, usageHistory(""))
			switch kind {
			case "no eligible usage":
				cacheWrite(t, history, usageHistory(""))
				cacheWrite(t, path, usageHeader)
			case "invalid original":
				cacheWrite(t, history, usageHistory(usageExtras)+"{")
				cacheWrite(t, path, usageHeader)
			case "wrong prefix":
				cacheWrite(t, path, usageHistory(usageExtras)[:len(usageHistory(""))])
			case "symlink":
				require.NoError(t, os.Symlink(other, path))
			case "hard link":
				require.NoError(t, os.Link(other, path))
			case "public":
				cacheWrite(t, path, usageHistory(""))
				require.NoError(t, os.Chmod(path, 0644))
			case "too long":
				cacheWrite(t, path, usageHistory("")+"extra")
			}
			original, err := os.ReadFile(history)
			require.NoError(t, err)
			before, err := os.Lstat(path)
			require.NoError(t, err)
			for _, apply := range []bool{false, true} {
				r, err := PruneUsage(t.Context(), state, UsagePolicy{Delete: apply})
				require.NoError(t, err)
				require.Zero(t, r.Selected)
				require.Zero(t, r.Removed)
				require.Equal(t, errUsageStage.Error(), r.Logs[0].Reason)
				after, err := os.Lstat(path)
				require.NoError(t, err)
				require.True(t, os.SameFile(before, after))
				require.FileExists(t, other)
				checkUsageFile(t, events, usageEvent(usageExtras))
				got, err := os.ReadFile(history)
				require.NoError(t, err)
				require.Equal(t, original, got)
			}
		})
	}
}

func TestUsagePruneLongImportedID(t *testing.T) {
	t.Parallel()
	// A valid 255-byte history name must also fit while staged.
	state := t.TempDir()
	sessions := filepath.Join(state, "sessions")
	id := strings.Repeat("x", 255-len(sessionFileSuffix))
	history := filepath.Join(sessions, id+sessionFileSuffix)
	cacheWrite(t, history, strings.Replace(usageHistory(usageExtras), "example", id, 1))
	cacheWrite(t, filepath.Join(sessions, id+sidecarSuffix), `{"source":"run","created":"2025-11-30T12:34:56Z"}`)
	cacheWrite(t, filepath.Join(sessions, id+".lock"), "")
	cacheWrite(t, filepath.Join(sessions, id+cacheLeaseSuffix), "")
	for _, apply := range []bool{false, true} {
		r, err := PruneUsage(t.Context(), state, UsagePolicy{Delete: apply})
		require.NoError(t, err)
		require.Equal(t, int64(len(usageExtras)), r.Selected, "%+v", r.Logs)
		if apply {
			require.Equal(t, r.Selected, r.Removed)
		}
	}
	checkUsageFile(t, history, strings.Replace(usageHistory(""), "example", id, 1))
}
