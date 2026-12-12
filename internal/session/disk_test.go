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
	diskWrite(t, root, "sessions/one.session.jsonl", big+long+input("external", b)+long)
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
