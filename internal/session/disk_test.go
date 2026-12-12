package session_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"

	"github.com/viktordanov/uah/internal/images"
	"github.com/viktordanov/uah/internal/session"
)

func diskWrite(t *testing.T, root, path, body string) int64 {
	t.Helper()
	p := filepath.Join(root, path)
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o700))
	require.NoError(t, os.WriteFile(p, []byte(body), 0o600))

	return int64(len(body))
}

func TestDiskUsageCategories(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	add := func(path, body string) int64 { return diskWrite(t, root, path, body) }
	stamp := time.Now().UTC().Truncate(time.Second).Add(-48 * time.Hour)
	history := add("sessions/root.uah.json", fmt.Sprintf(`{"last_activity":%q}`, stamp.Format(time.RFC3339)))
	history += add("sessions/root.compaction.jsonl", "summary")
	history += add("sessions/root.checkpoint.json", "checkpoint")
	history += add("sessions/root.session.jsonl", "saved transcript")
	runs := add("runs/a/summary.json", `{"session_id":"root","started_at":"2020-01-02T03:04:05Z"}`)
	runs += add("runs/a/events.jsonl", "events")
	runs += add("runs/b/summary.json", "{")
	runs += add("runs/b/request.json", `{"session_id":"root"}`)
	tools := add("sessions/operations/root/op1/out", "tool out")
	tools += add("sessions/operations/root/op2/err", "tool error")
	legacy := add("sessions/operations/root/tmp/go-build/1/a", "old")
	legacy += add("sessions/operations/root/review-tmp/go-build/a", "review")
	scratch := add("sessions/operations/root/review-tmp/note", "a document")
	scratch += add("sessions/operations/root/tmp/elsewhere/go-build/x", "nested")
	scratch += add("sessions/operations/root/tmp/uah-cache/go-build/x", "no ownership")
	child := add("sessions/subagent-1.uah.json", `{"parent":"root"}`)
	orphan := add("runs/partial/events.jsonl", "no session ID")
	other := add("sessions/unknown.tmp", "leftover")
	add("uah.db", "not counted")
	add("logs/app.log", "not counted")
	add("config.toml", "not counted")

	got, err := session.DiskUsage(t.Context(), root)
	require.NoError(t, err)
	require.Len(t, got.Sessions, 2)
	parent := got.Sessions[0]
	assert.Equal(t, "root", parent.ID)
	assert.Equal(t, stamp, parent.LastActivity)
	assert.InDelta(t, 48*60*60, parent.AgeSeconds, 10)
	want := history + runs + tools + legacy + scratch
	assert.Equal(t, session.DiskBytes{
		Transcript: history, Runs: runs, Tools: tools, Legacy: legacy, Scratch: scratch, Total: want,
	}, parent.Bytes)
	assert.Equal(t, "subagent-1", got.Sessions[1].ID)
	assert.Equal(t, "root", got.Sessions[1].Parent)
	assert.Equal(t, child, got.Sessions[1].Bytes.Total)
	assert.Equal(t, session.DiskBytes{Runs: orphan, Other: other, Total: orphan + other}, got.Shared)
	assert.Equal(t, want+child+orphan+other, got.Total.Total)
}

func TestDiskUsageImages(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	image := func(c string) images.Image {
		return images.Image{Label: images.Label(1), Ref: strings.Repeat(c, 64) + ".png", Width: 1, Height: 1}
	}
	a, b, orphan := image("a"), image("b"), image("c")
	first := diskWrite(t, root, "images/"+a.Ref, "one")
	shared := diskWrite(t, root, "images/"+b.Ref, "two")
	shared += diskWrite(t, root, "images/"+orphan.Ref, "unreferenced")
	input := func(kind string, img images.Image) string {
		b, err := json.Marshal(images.Join("image", []images.Image{img}))
		require.NoError(t, err)
		return fmt.Sprintf(`{"type":"item","data":{"Item":{"Kind":"input","Data":{"Kind":%q,"Payload":%s}}}}`+"\n", kind, b)
	}
	// A tool result larger than the attribution limit must not obscure
	// the next input. Make the input itself span several read buffers.
	big := strings.Repeat("x", 9<<20) + "\n"
	long := strings.Replace(input("external", a), "image", strings.Repeat("x", 128<<10), 1)
	escaped := strings.ReplaceAll(long, "uah-image ", `\u0075ah-image\u0020`)
	require.NotEqual(t, long, escaped)
	diskWrite(t, root, "sessions/one.session.jsonl", big+escaped+input("external", b)+escaped)
	// Neither a developer message nor the uncommitted input at EOF
	// makes the first image shared.
	diskWrite(t, root, "sessions/two.session.jsonl", input("developer", a)+strings.TrimSpace(input("external", a)))
	sc, err := json.Marshal(session.Sidecar{Queued: []string{images.Join("queued", []images.Image{b})}})
	require.NoError(t, err)
	diskWrite(t, root, "sessions/two.uah.json", string(sc))

	got, err := session.DiskUsage(t.Context(), root)
	require.NoError(t, err)
	assert.Equal(t, first+shared, got.Total.Images)
	assert.Equal(t, shared, got.Shared.Images)
	require.Len(t, got.Sessions, 2)
	for _, entry := range got.Sessions {
		if entry.ID == "one" {
			assert.Equal(t, first, entry.Bytes.Images)
		} else {
			assert.Zero(t, entry.Bytes.Images)
		}
	}
}

func TestDiskUsageOwnedCache(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	id := uuid.NewString()
	dir := filepath.Join(root, "sessions/operations/abc/tmp/uah-cache/go-build")
	marker := diskWrite(t, dir, ".uah-cache-id", id+"\n")
	data := diskWrite(t, dir, "aa/output", "cache data")
	fi, err := os.Stat(dir)
	require.NoError(t, err)
	stat := fi.Sys().(*syscall.Stat_t)
	record := fmt.Sprintf(`{"version":1,"session_id":"abc","caches":[{"scratch":"tmp","id":%q,"device":%d,"inode":%d}]}`,
		id, stat.Dev, stat.Ino)
	const manifest = "sessions/abc.caches.json"
	check := func(managed bool) {
		t.Helper()
		got, err := session.DiskUsage(t.Context(), root)
		require.NoError(t, err)
		if managed {
			assert.Equal(t, marker+data, got.Total.Managed)
			assert.Zero(t, got.Total.Scratch)
		} else {
			assert.Zero(t, got.Total.Managed)
			assert.Equal(t, marker+data, got.Total.Scratch)
		}
	}
	check(false)
	duplicate := strings.ReplaceAll(record, "]", ",{\"scratch\":\"tmp\"}]")
	for _, bad := range []string{"{", duplicate, strings.ReplaceAll(record, "abc", "other"), strings.ReplaceAll(record, id, uuid.NewString()),
		strings.ReplaceAll(record, "tmp", "review-tmp"), strings.ReplaceAll(record, `"inode":`, `"wrong":`)} {
		diskWrite(t, root, manifest, bad)
		check(false)
	}
	diskWrite(t, root, manifest, record)
	check(true)
	diskWrite(t, dir, ".uah-cache-id", uuid.NewString()+"\n")
	check(false)

	removal, err := session.PlanRemoval(root, "abc")
	require.NoError(t, err)
	assert.Contains(t, removal.Paths, filepath.Join(root, manifest))
	require.NoError(t, removal.Remove())
	after, err := session.DiskUsage(t.Context(), root)
	require.NoError(t, err)
	assert.Empty(t, after.Sessions, "no orphaned ownership records")
}

func TestDiskUsageLinksAndSpecialFiles(t *testing.T) {
	t.Parallel()
	root, outside := t.TempDir(), t.TempDir()
	diskWrite(t, outside, "summary.json", `{"session_id":"other"}`)
	diskWrite(t, outside, "secret", "do not follow this link")
	n := diskWrite(t, root, "sessions/operations/root/tmp/a", "hard link")
	require.NoError(t, os.Link(filepath.Join(root, "sessions/operations/root/tmp/a"), filepath.Join(root, "sessions/operations/root/tmp/b")))
	require.NoError(t, os.MkdirAll(filepath.Join(root, "runs/run"), 0o700))
	for _, pair := range [][2]string{
		{"images", outside}, {"sessions/link.uah.json", filepath.Join(outside, "secret")},
		{"sessions/operations/root/tmp/go-build", outside}, {"runs/run/summary.json", filepath.Join(outside, "summary.json")},
		{"sessions/operations/root/tmp/loop", root},
	} {
		require.NoError(t, os.Symlink(pair[1], filepath.Join(root, pair[0])))
	}
	require.NoError(t, unix.Mkfifo(filepath.Join(root, "runs/run/request.json"), 0o600))
	m := diskWrite(t, root, "runs/run/events.jsonl", "unattributed")

	got, err := session.DiskUsage(t.Context(), root)
	require.NoError(t, err)
	require.Len(t, got.Sessions, 1)
	assert.Equal(t, "root", got.Sessions[0].ID)
	assert.Equal(t, 6, got.Skipped)
	assert.Equal(t, n+m, got.Total.Total)
	assert.Equal(t, n, got.Shared.Other)
	assert.Equal(t, m, got.Shared.Runs)

	_, err = session.DiskUsage(t.Context(), filepath.Join(root, "images"))
	assert.Error(t, err, "state directory itself is a symlink")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = session.DiskUsage(ctx, root)
	assert.ErrorIs(t, err, context.Canceled)
}

func TestDiskUsageImportedActivity(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	const history = `{"type":"session","data":{"Version":2,"Session":{"ID":"import","CreatedAt":"2019-01-01T00:00:00Z"}}}
{"type":"item","data":{"Item":{"Sequence":1,"RecordedAt":"2020-04-04T00:00:00Z","Kind":"input","Data":{"Kind":"external","Payload":"hello"}}}}
{"type":"item","data":{"Item":{"Sequence":2,"RecordedAt":"2020-04-03T00:00:00Z","Kind":"turn","Data":{}}}}
{"type":"operation","data":{"Item":{"RecordedAt":"2027-01-01T00:00:00Z"}}}
{"type":"item","data":{"Item":{"Sequence":3,"RecordedAt":"2028-01-01T00:00:00Z"}}}`
	// The last item above is syntactically valid but lacks its committing
	// newline. The last committed item also predates the preceding one.
	for _, id := range []string{"plain", "import", "held", "later-item"} {
		diskWrite(t, root, "sessions/"+id+".session.jsonl", history)
	}
	const converted = `{"created":"2024-01-01T00:00:00Z","last_activity":"2025-01-01T00:00:00Z"`
	diskWrite(t, root, "sessions/import.uah.json", converted+"}")
	diskWrite(t, root, "sessions/held.uah.json", converted+`,"held":["findings"]}`)
	diskWrite(t, root, "sessions/later-item.uah.json", `{"created":"2019-01-01T00:00:00Z","held":["earlier"]}`)
	diskWrite(t, root, "sessions/never.uah.json", `{"created":"2024-01-01T00:00:00Z"}`)

	unused, err := session.Unused(root, nil)
	require.NoError(t, err)
	require.Len(t, unused, 5)
	want := map[string]time.Time{}
	for _, info := range unused {
		want[info.ID] = info.LastActivity
	}
	assert.Equal(t, "2020-04-03", want["import"].Format(time.DateOnly))
	assert.Equal(t, "2025-01-01", want["held"].Format(time.DateOnly))
	got, err := session.DiskUsage(t.Context(), root)
	require.NoError(t, err)
	require.Len(t, got.Sessions, len(want))
	for _, row := range got.Sessions {
		assert.Equal(t, want[row.ID], row.LastActivity, row.ID)
	}
	assert.Equal(t, history, readDiskTranscript(t, root, "import"))
	assert.NoFileExists(t, filepath.Join(root, "sessions", "import.lock"))
	assert.NoFileExists(t, filepath.Join(root, "uah.db"))
}

func readDiskTranscript(t *testing.T, root, id string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, "sessions", id+".session.jsonl"))
	require.NoError(t, err)

	return string(b)
}

func TestDiskUsageLargeTranscriptTail(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	path := filepath.Join(root, "sessions", "large.session.jsonl")
	require.NoError(t, os.Mkdir(filepath.Dir(path), 0o700))
	f, err := os.Create(path)
	require.NoError(t, err)
	write := func(s string) {
		t.Helper()
		_, err := f.WriteString(s)
		require.NoError(t, err)
	}
	block := strings.Repeat("x", 64<<10)
	// All three records are larger than the image attribution limit.
	// The operation has an item-shaped field, and the final item is torn.
	for _, record := range []struct{ kind, date string }{
		{"item", "2020-02-01"}, {"operation", "2023-02-01"}, {"item", "2025-02-01"},
	} {
		write(`{"data":{"Item":{"Sequence":1,"Kind":"tool_call_status","Data":"`)
		for range 129 {
			write(block)
		}
		if record.date != "2025-02-01" {
			write(fmt.Sprintf(`","RecordedAt":"%sT12:34:56.001Z"}},"type":%q}`+"\n", record.date, record.kind))
		}
	}
	require.NoError(t, f.Close())
	before, err := os.Stat(path)
	require.NoError(t, err)
	got, err := session.DiskUsage(t.Context(), root)
	require.NoError(t, err)
	require.Len(t, got.Sessions, 1)
	assert.Equal(t, "2020-02-01T12:34:56.001Z", got.Sessions[0].LastActivity.Format(time.RFC3339Nano))
	assert.Equal(t, before.Size(), got.Total.Transcript)
	after, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, before.Size(), after.Size())
	assert.Equal(t, before.ModTime(), after.ModTime())
}

func TestDiskUsageRunAndLiveActivity(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	const item = `{"type":"item","data":{"Item":{"Sequence":1,"RecordedAt":"2022-01-01T00:00:00Z"}}}` + "\n"
	const imported = `{"created":"2025-01-01T00:00:00Z","last_activity":"2025-01-02T00:00:00Z"}`
	diskWrite(t, root, "sessions/done.uah.json", imported)
	diskWrite(t, root, "sessions/request.uah.json", imported)
	diskWrite(t, root, "sessions/request.session.jsonl", item)
	diskWrite(t, root, "runs/request/request.json", `{"session_id":"request"}`)
	diskWrite(t, root, "sessions/onlyrun.uah.json", `{"created":"2025-01-01T00:00:00Z"}`)
	diskWrite(t, root, "runs/onlyrun/summary.json", `{"session_id":"onlyrun","started_at":"2024-01-02T00:00:00Z"}`)
	diskWrite(t, root, "sessions/done.session.jsonl", item)
	diskWrite(t, root, "runs/done/summary.json", `{"session_id":"done","started_at":"2023-01-01T00:00:00Z","wall_ms":2500}`)
	diskWrite(t, root, "sessions/live.session.jsonl", item)
	diskWrite(t, root, "sessions/live.uah.json", `{"last_activity":"2020-01-01T00:00:00Z"}`)
	diskWrite(t, root, "runs/live/summary.json", `{"session_id":"live","started_at":"2021-01-01T00:00:00Z","status":"running"}`)

	got, err := session.DiskUsage(t.Context(), root)
	require.NoError(t, err)
	want := map[string]string{
		"done":    "2023-01-01T00:00:02.5Z",
		"live":    "2022-01-01T00:00:00Z",
		"request": "2022-01-01T00:00:00Z",
		"onlyrun": "2024-01-02T00:00:00Z",
	}
	require.Len(t, got.Sessions, len(want))
	for _, row := range got.Sessions {
		assert.Equal(t, want[row.ID], row.LastActivity.Format(time.RFC3339Nano), row.ID)
	}
}

func TestDiskUsageReorderedImport(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	const older = `{"type":"session","data":{"Version":2,"Session":{"ID":"import","CreatedAt":"2018-01-01T00:00:00Z"}}}
{"type":"item","data":{"Item":{"Sequence":1,"RecordedAt":"2019-01-01T00:00:00Z","Kind":"turn","Data":{}}}}
`
	// Include a fake timestamp in a nested object and in the quoted text.
	// Unicode escapes and escaped quotes cross both read and string chunks.
	text := strings.Repeat("x", 4094) + strings.Repeat(`\u0041\\\"RecordedAt\":\"2026-01-01T00:00:00Z\"`, 5000)
	const stamp = "2021-08-03T11:23:02.321Z"
	line := `{"data":{"Item":{"Data":{"text":"` + text + `","RecordedAt":"2024-01-01T00:00:00Z"},"Kind":"turn","Sequence":2,"RecordedAt":"` + stamp + `"}},"type":"item"}`
	diskWrite(t, root, "sessions/import.session.jsonl", older+line+"\n")
	diskWrite(t, root, "sessions/import.uah.json", `{"created":"2025-01-01T00:00:00Z"}`)
	unused, err := session.Unused(root, nil)
	require.NoError(t, err)
	require.Len(t, unused, 1)
	require.Equal(t, stamp, unused[0].LastActivity.Format(time.RFC3339Nano))
	got, err := session.DiskUsage(t.Context(), root)
	require.NoError(t, err)
	require.Len(t, got.Sessions, 1)
	assert.Equal(t, unused[0].LastActivity, got.Sessions[0].LastActivity)
}

func TestDiskUsageOrphanScratchMtime(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	old := time.Date(2019, 1, 1, 0, 0, 0, 0, time.UTC)
	recent := old.Add(48 * time.Hour)
	for id, rel := range map[string]string{
		"tmp": "tmp", "review": "review-tmp", "cache": "tmp/uah-cache", "review-cache": "review-tmp/uah-cache",
	} {
		op := filepath.Join(root, "sessions", "operations", id)
		target := filepath.Join(op, rel)
		diskWrite(t, target, "last", "gone")
		require.NoError(t, os.Remove(filepath.Join(target, "last")))
		// Pin every parent independently of filesystem clock resolution.
		for p := filepath.Dir(target); ; p = filepath.Dir(p) {
			require.NoError(t, os.Chtimes(p, old, old))
			if p == op {
				break
			}
		}
		require.NoError(t, os.Chtimes(target, recent, recent))
	}
	got, err := session.DiskUsage(t.Context(), root)
	require.NoError(t, err)
	require.Len(t, got.Sessions, 4)
	for _, row := range got.Sessions {
		assert.Equal(t, recent, row.LastActivity, row.ID)
		assert.Zero(t, row.Bytes)
	}
}

func TestDiskUsageImportedNames(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	const id = "project_1.v2"
	const parent = "old_project.1"
	n := diskWrite(t, root, "sessions/"+id+".session.jsonl", `{"type":"item","data":{"Item":{"RecordedAt":"2021-01-01T00:00:00Z"}}}`+"\n")
	n += diskWrite(t, root, "sessions/"+id+".uah.json", `{"parent":"old_project.1"}`)
	n += diskWrite(t, root, "sessions/"+id+".lock", "")
	runs := diskWrite(t, root, "runs/test/summary.json", `{"session_id":"project_1.v2"}`)
	scratch := diskWrite(t, root, "sessions/operations/"+id+"/tmp/file", "bytes")
	other := diskWrite(t, root, "sessions/bad\nID.uah.json", "{}")
	shared := diskWrite(t, root, "runs/other/request.json", `{"session_id":"../bad"}`)
	got, err := session.DiskUsage(t.Context(), root)
	require.NoError(t, err)
	require.Len(t, got.Sessions, 1)
	row := got.Sessions[0]
	assert.Equal(t, id, row.ID)
	assert.Equal(t, parent, row.Parent)
	assert.Equal(t, n, row.Bytes.Transcript)
	assert.Equal(t, runs, row.Bytes.Runs)
	assert.Equal(t, scratch, row.Bytes.Scratch)
	assert.Equal(t, other+shared, got.Shared.Total)
	assert.Equal(t, "project週", session.ShortID("project週一"))
}
