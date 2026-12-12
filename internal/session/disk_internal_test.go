package session

import (
	"context"
	"encoding/json"
	"io"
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

func TestDiskUsageStreamedScalars(t *testing.T) {
	t.Parallel()
	const prefix = `{"data":{"Item":{"Data":`
	const suffix = `,"RecordedAt":"2021-08-03T11:23:02Z"}},"type":"item"}` + "\n"
	large := strings.Repeat("x", 256<<10)
	digits := strings.Repeat("7", 256<<10)
	spaces := strings.Repeat(" ", 256<<10)
	line := prefix + `{"` + large + `": ["` + large + `",` + spaces + digits + `, -0.` + digits + `e+` + digits + `]}` + suffix
	src := io.NewSectionReader(strings.NewReader(line), 0, int64(len(line)))
	stream := diskLineReader{ctx: t.Context(), src: src, remaining: src.Size(), buf: make([]byte, 997)}
	// No single huge token or run of whitespace reaches the decoder.
	compact, err := io.ReadAll(&stream)
	require.NoError(t, err)
	require.True(t, json.Valid(compact))
	assert.Less(t, len(compact), 10<<10)
	assert.Less(t, cap(stream.fragment), 10<<10)
	read := func(s string) diskActivityRecord {
		t.Helper()
		section := io.NewSectionReader(strings.NewReader(s), 0, int64(len(s)))
		record, err := readDiskActivity(t.Context(), section, make([]byte, 997))
		require.NoError(t, err)

		return record
	}
	got := read(line)
	assert.Equal(t, diskText("item"), got.Type)
	assert.Equal(t, diskText("2021-08-03T11:23:02Z"), got.Data.Item.RecordedAt)

	for name, bad := range map[string]string{
		"invalid escape in discarded suffix": prefix + `"` + large + `\q"` + suffix,
		"bad unicode escape":                 prefix + `"` + large + `\uXX00"` + suffix,
		"unescaped control":                  prefix + `"` + large + "\x00" + `"` + suffix,
		"invalid leading zero":               prefix + "0" + digits + suffix,
		"broken structure":                   prefix + `["` + large + `"` + suffix,
		"changed line boundary":              prefix + "\nnull" + suffix,
		"no terminal newline":                strings.TrimSuffix(line, "\n"),
		"array instead of timestamp":         prefix + `null,"RecordedAt":[` + strings.Repeat("0,", 1<<16) + `0]}},"type":"item"}` + "\n",
	} {
		assert.Zero(t, read(bad), name)
	}
}

func TestDiskUsageStreamedReadRace(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "changing.session.jsonl")
	line := `{"data":{"Item":{"Data":"` + strings.Repeat("x", 160<<10) + `","RecordedAt":"2021-08-03T11:23:02Z"}},"type":"item"}` + "\n"
	require.NoError(t, os.WriteFile(path, []byte(line), 0o600))
	file, err := os.Open(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = file.Close() })
	section := func() *io.SectionReader { return io.NewSectionReader(file, 0, int64(len(line))) }
	ctx, cancel := context.WithCancel(t.Context())
	stream := diskLineReader{ctx: ctx, src: section(), remaining: int64(len(line)), buf: make([]byte, 256)}
	_, err = stream.Read(make([]byte, 256))
	require.NoError(t, err)
	cancel()
	_, err = io.Copy(io.Discard, &stream)
	assert.ErrorIs(t, err, context.Canceled)

	// Remove just the committing newline between measuring the line and
	// opening the section. The remaining bytes are still valid JSON.
	require.NoError(t, os.Truncate(path, int64(len(line)-1)))
	record, err := readDiskActivity(t.Context(), section(), make([]byte, 997))
	require.NoError(t, err)
	assert.Zero(t, record)
	require.NoError(t, file.Close())
	_, err = readDiskActivity(t.Context(), section(), make([]byte, 997))
	assert.ErrorIs(t, err, os.ErrClosed)
}

func TestDiskUsageHeaderOnly(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	dir := filepath.Join(root, "sessions")
	require.NoError(t, os.Mkdir(dir, 0o700))
	write := func(name, text string) {
		t.Helper()
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600))
	}
	const header = `{"type":"session","data":{"Version":2,"Session":{"ID":"copy","CreatedAt":"2018-03-04T00:00:00Z"}}}` + "\n"
	write("copy"+sessionFileSuffix, header)
	write("large"+sessionFileSuffix, strings.Replace(header, `"copy"`, `"large","body":"`+strings.Repeat("x", 128<<10)+`"`, 1)+`{"type":"item"`)
	write("later"+sessionFileSuffix, strings.Replace(header, "copy", "later", 1))
	write("later"+sidecarSuffix, `{"last_activity":"2022-10-15T00:00:00Z"}`)
	write("converted"+sessionFileSuffix, strings.Replace(header, "copy", "converted", 1))
	write("converted"+sidecarSuffix, `{"created":"2025-02-02T00:00:00Z"}`)
	got, err := DiskUsage(t.Context(), root)
	require.NoError(t, err)
	require.Len(t, got.Sessions, 4)
	for _, row := range got.Sessions {
		want := "2018-03-04"
		if row.ID == "later" {
			want = "2022-10-15"
		}
		assert.Equal(t, want, row.LastActivity.Format(time.DateOnly), row.ID)
	}
}
