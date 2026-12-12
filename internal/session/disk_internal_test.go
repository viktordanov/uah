package session

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// Pause at the same point as a scan whose Readdir finished just before
// the session cleaned up. No sleep or race with a background goroutine.
func listedDiskFile(t *testing.T, root string) diskFile {
	t.Helper()
	dir, err := os.Open(root)
	require.NoError(t, err)
	t.Cleanup(func() { _ = dir.Close() })
	files, err := dir.Readdir(1)
	require.NoError(t, err)
	require.Len(t, files, 1)

	return diskFile{FileInfo: files[0], dir: dir}
}

func TestDiskUsageDisappearingDirectory(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	path := filepath.Join(root, "go-build")
	require.NoError(t, os.Mkdir(path, 0o700))
	entry := listedDiskFile(t, root)
	require.NoError(t, os.Remove(path))

	ctx := t.Context()
	row := &SessionDisk{ID: "test"}
	scan := diskScan{rows: map[string]*SessionDisk{row.ID: row}}
	check := func(want error) {
		t.Helper()
		n, modified, err := scan.measure(ctx, entry)
		assert.ErrorIs(t, err, want)
		assert.Zero(t, n)
		assert.Zero(t, modified)
		assert.ErrorIs(t, scan.goCache(ctx, entry.dir, row, "tmp", entry), want)
		assert.ErrorIs(t, scan.run(ctx, entry), want)
		err = scan.children(ctx, entry.dir, entry.Name(), func(diskFile) error {
			t.Fatal("visited contents of a replacement directory")
			return nil
		})
		assert.ErrorIs(t, err, want)
		assert.Zero(t, row.Bytes)
		assert.Zero(t, scan.shared)
	}
	check(nil)
	assert.Zero(t, scan.skipped)
	outside := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(outside, "data"), []byte("outside"), 0o600))
	require.NoError(t, os.Symlink(outside, path))
	check(nil)
	assert.Equal(t, 4, scan.skipped)
	require.NoError(t, entry.dir.Close())
	check(unix.EBADF)
}

func TestDiskUsageTranscriptSnapshot(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	path := filepath.Join(root, "import.session.jsonl")
	const first = `{"type":"item","data":{"Item":{"RecordedAt":"2020-01-01T00:00:00Z"}}}` + "\n"
	const last = `{"type":"item","data":{"Item":{"RecordedAt":"2021-01-01T00:00:00Z"}}}`
	require.NoError(t, os.WriteFile(path, []byte(first+last), 0o600))
	entry := listedDiskFile(t, root)
	var scan diskScan
	check := func() {
		t.Helper()
		row := &SessionDisk{}
		require.NoError(t, scan.transcript(t.Context(), row, entry))
		assert.Equal(t, "2020-01-01", row.recorded.Format(time.DateOnly))
	}
	// A concurrent append must not commit an item beyond the measured bytes.
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	require.NoError(t, err)
	_, err = f.WriteString("\n")
	require.NoError(t, err)
	require.NoError(t, f.Close())
	check()
	// A resume may truncate an unfinished line after enumeration.
	require.NoError(t, os.Truncate(path, int64(len(first))))
	check()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	require.ErrorIs(t, scan.transcript(ctx, &SessionDisk{}, entry), context.Canceled)

	outside := filepath.Join(t.TempDir(), "other")
	require.NoError(t, os.WriteFile(outside, []byte(last+"\n"), 0o600))
	for _, link := range []func(string, string) error{os.Symlink, os.Link} {
		require.NoError(t, os.Remove(path))
		require.NoError(t, link(outside, path))
		row := &SessionDisk{}
		require.NoError(t, scan.transcript(t.Context(), row, entry))
		assert.Zero(t, row.recorded)
	}
	assert.Equal(t, 2, scan.skipped)
	require.NoError(t, entry.dir.Close())
	assert.ErrorIs(t, scan.transcript(t.Context(), &SessionDisk{}, entry), unix.EBADF)
}

func TestDiskUsageTimestampAtBlockBoundaries(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	const item = `{"type":"item","data":{"Item":{"Sequence":4,"RecordedAt":"2018-03-04T00:00:00Z"}}}` + "\n"
	require.NoError(t, os.Mkdir(filepath.Join(root, "sessions"), 0o700))
	const size = 64 << 10
	for i, extra := range []int{size - len(item) - 1, size - len(item), size - len(item) + 1, size - 1, size, size + 1} {
		path := filepath.Join(root, "sessions", string(rune('a'+i))+sessionFileSuffix)
		require.NoError(t, os.WriteFile(path, []byte("{}\n"+item+strings.Repeat("x", extra)), 0o600))
	}
	got, err := DiskUsage(t.Context(), root)
	require.NoError(t, err)
	require.Len(t, got.Sessions, 6)
	for _, row := range got.Sessions {
		assert.Equal(t, "2018-03-04", row.LastActivity.Format(time.DateOnly), row.ID)
	}
}
