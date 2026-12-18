package session

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"

	"github.com/viktordanov/uah-core/run/harness"
)

// ageTree sets the modification time of root and everything under it.
func ageTree(t *testing.T, root string, when time.Time) {
	t.Helper()
	var dirs []string
	require.NoError(t, filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			dirs = append(dirs, path)
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 {
			tv := unix.NsecToTimeval(when.UnixNano())
			return unix.Lutimes(path, []unix.Timeval{tv, tv})
		}

		return os.Chtimes(path, when, when)
	}))
	// Deepest first: setting a child's time does not touch its parent's,
	// but creating it did.
	for i := len(dirs) - 1; i >= 0; i-- {
		require.NoError(t, os.Chtimes(dirs[i], when, when))
	}
}

// scratchSession is cacheSession with scratch in both scratch directories:
// 10 bytes in TempDir, a link out of it, a read-only tree, and 4 bytes in
// ReviewTempDir, all as old as the session.
func scratchSession(t *testing.T, state, id string, age time.Duration, outside string) cacheFixture {
	t.Helper()
	f := cacheSession(t, state, id, "", age)
	temp := TempDir(f.sessions, id)
	cacheWrite(t, filepath.Join(temp, "bin", "app"), "hello")
	cacheWrite(t, filepath.Join(temp, "clone", "sub", "file"), "abc")
	mod := filepath.Join(temp, "mod", "pkg@v1")
	cacheWrite(t, filepath.Join(mod, "x.go"), "go")
	require.NoError(t, os.Chmod(filepath.Join(mod, "x.go"), 0o444))
	require.NoError(t, os.Chmod(mod, 0o555))
	require.NoError(t, os.Symlink(outside, filepath.Join(temp, "link")))
	cacheWrite(t, filepath.Join(ReviewTempDir(f.sessions, id), "review.diff"), "diff")
	old := time.Now().Add(-age)
	ageTree(t, temp, old)
	ageTree(t, ReviewTempDir(f.sessions, id), old)
	t.Cleanup(func() { _ = os.Chmod(mod, 0o700) })

	return f
}

func scratchItem(t *testing.T, out ScratchPrune, path string) ScratchItem {
	t.Helper()
	for _, item := range out.Items {
		if item.Path == path {
			return item
		}
	}
	require.Failf(t, "no scratch item", "%s in %+v", path, out.Items)

	return ScratchItem{}
}

func TestPruneScratchIdleSessions(t *testing.T) {
	t.Parallel()
	state := t.TempDir()
	outsideDir := t.TempDir()
	outside := filepath.Join(outsideDir, "keep")
	cacheWrite(t, outside, "outside")
	idle := scratchSession(t, state, "idle", 30*24*time.Hour, outside)
	warm := scratchSession(t, state, "warm", time.Hour, outside)
	busy := scratchSession(t, state, "busy", 30*24*time.Hour, outside)
	lease, err := os.Open(filepath.Join(busy.sessions, "busy"+cacheLeaseSuffix))
	require.NoError(t, err)
	t.Cleanup(func() { _ = lease.Close() })
	require.NoError(t, unix.Flock(int(lease.Fd()), unix.LOCK_SH|unix.LOCK_NB))

	// A session last opened before leases existed has a runner lock and
	// no lease, and is cleaned all the same.
	sessions := filepath.Join(state, "sessions")
	old := time.Now().Add(-30 * 24 * time.Hour)
	require.NoError(t, writeSidecar(sessions, "nolease", Sidecar{Source: SourceRun, Created: old, LastActivity: old}))
	cacheWrite(t, filepath.Join(sessions, "nolease"+sessionFileSuffix), "{}\n")
	unlock, err := harness.LockSession(state, "nolease")
	require.NoError(t, err)
	require.NoError(t, unlock())
	cacheWrite(t, filepath.Join(TempDir(sessions, "nolease"), "data"), "data")
	for _, path := range []string{filepath.Join(sessions, "nolease"+sessionFileSuffix), filepath.Join(sessions, "nolease.lock")} {
		require.NoError(t, os.Chtimes(path, old, old))
	}
	ageTree(t, TempDir(sessions, "nolease"), old)

	rel := func(id, scratch string) string { return filepath.Join("sessions", "operations", id, scratch) }
	age := 14 * 24 * time.Hour
	preview, err := PruneScratch(t.Context(), state, ScratchPolicy{OlderThan: age})
	require.NoError(t, err)
	assert.True(t, preview.DryRun)
	require.Len(t, preview.Items, 7, "%+v", preview.Items)
	assert.Equal(t, int64(3*14+4), preview.Scratch)
	assert.Equal(t, int64(10+4+4), preview.Selected)
	assert.Zero(t, preview.Removed)
	item := scratchItem(t, preview, rel("idle", TempDirName))
	assert.Equal(t, scratchWouldDelete, item.Action)
	assert.Equal(t, int64(10), item.Bytes, "the managed cache and the link's target are not scratch")
	assert.Equal(t, scratchWouldDelete, scratchItem(t, preview, rel("idle", ReviewTempDirName)).Action)
	assert.Equal(t, scratchWouldDelete, scratchItem(t, preview, rel("nolease", TempDirName)).Action)
	assert.Equal(t, "too recent", scratchItem(t, preview, rel("warm", TempDirName)).Reason)
	assert.Equal(t, "open session, busy child or background job", scratchItem(t, preview, rel("busy", TempDirName)).Reason)
	assert.FileExists(t, filepath.Join(TempDir(idle.sessions, "idle"), "bin", "app"))
	_, err = os.Stat(filepath.Join(sessions, "nolease"+cacheLeaseSuffix))
	assert.ErrorIs(t, err, fs.ErrNotExist, "a prune never creates a lease")
	assert.Empty(t, scratchNotes(t, sessions, "idle"), "a preview leaves no note")

	out, err := PruneScratch(t.Context(), state, ScratchPolicy{OlderThan: age, Delete: true})
	require.NoError(t, err)
	assert.False(t, out.DryRun)
	assert.Equal(t, int64(18), out.Removed)
	assert.Equal(t, int64(10), scratchItem(t, out, rel("idle", TempDirName)).Removed)
	for _, dir := range []string{TempDir(sessions, "idle"), ReviewTempDir(sessions, "idle"), TempDir(sessions, "nolease")} {
		names, err := os.ReadDir(dir)
		require.NoError(t, err, "the scratch directory itself stays")
		for _, e := range names {
			assert.Equal(t, cacheRoot, e.Name(), "only the managed cache is left in %s", dir)
		}
	}
	assert.FileExists(t, idle.payload, "the managed cache is --caches's")
	assert.FileExists(t, outside, "a link is removed, never followed")
	assert.FileExists(t, filepath.Join(TempDir(sessions, "warm"), "bin", "app"))
	assert.FileExists(t, filepath.Join(TempDir(sessions, "busy"), "bin", "app"))
	assert.FileExists(t, warm.payload)
	_, err = os.Stat(filepath.Join(sessions, "nolease"+cacheLeaseSuffix))
	assert.ErrorIs(t, err, fs.ErrNotExist)
	for _, id := range []string{"idle", "nolease"} {
		assert.Len(t, scratchNotes(t, sessions, id), 1, "one note for both of %s's scratch directories", id)
	}
	for _, id := range []string{"warm", "busy"} {
		assert.Empty(t, scratchNotes(t, sessions, id), "%s keeps its scratch", id)
	}
	sc, _, err := ReadSidecar(sessions, "nolease")
	require.NoError(t, err)
	assert.True(t, sc.LastActivity.Equal(old), "the note is no activity: %v", sc.LastActivity)

	again, err := PruneScratch(t.Context(), state, ScratchPolicy{OlderThan: age, Delete: true})
	require.NoError(t, err)
	assert.Zero(t, again.Removed)
	assert.Len(t, again.Items, 4, "emptied scratch is not listed again: %+v", again.Items)
	assert.Len(t, scratchNotes(t, sessions, "idle"), 1)
}

// scratchNotes are the session's held scratch notes.
func scratchNotes(t *testing.T, sessions, id string) []string {
	t.Helper()
	sc, _, err := ReadSidecar(sessions, id)
	require.NoError(t, err)
	var notes []string
	for _, text := range sc.Held {
		if strings.HasPrefix(text, scratchNotePrefix) {
			notes = append(notes, text)
		}
	}

	return notes
}

func TestHoldScratchNote(t *testing.T) {
	t.Parallel()
	first := time.Date(2026, 3, 1, 12, 0, 0, 0, time.Local)
	report := reportIDPrefix + "0b6c3f0e-6a8d-4b51-9e0f-3c2d1a0b9e8f"
	sc := Sidecar{Held: []string{"a review", "a shell record"}, HeldIDs: []string{"", report}}
	sc.holdScratchNote(first)
	require.Len(t, sc.HeldIDs, 3)
	assert.Equal(t, []string{"a review", "a shell record", ScratchNote(first)}, sc.Held)
	assert.Equal(t, []string{"", report}, sc.HeldIDs[:2])
	assert.True(t, strings.HasPrefix(sc.HeldIDs[2], reportIDPrefix), "the note is a report, never a task")
	assert.Equal(t, sc.HeldIDs, sc.heldIDs(), "the IDs survive a resume")
	assert.Contains(t, sc.Held[2], "this session's $TMPDIR was emptied on 2026-03-01")

	later := first.Add(48 * time.Hour)
	sc.holdScratchNote(later)
	assert.Equal(t, []string{"a review", "a shell record", ScratchNote(later)}, sc.Held, "a later note replaces an unread one")
	require.Len(t, sc.HeldIDs, 3)

	legacy := Sidecar{Held: []string{"old"}}
	legacy.holdScratchNote(first)
	assert.Equal(t, []string{"old", ScratchNote(first)}, legacy.Held)
	assert.Equal(t, "", legacy.HeldIDs[0], "a message without an ID keeps none")
}

func TestPruneScratchSkipsUnsafePaths(t *testing.T) {
	t.Parallel()
	state := t.TempDir()
	outside := t.TempDir()
	cacheWrite(t, filepath.Join(outside, "keep"), "outside")
	f := cacheSession(t, state, "linked", "", 30*24*time.Hour)
	review := ReviewTempDir(f.sessions, "linked")
	require.NoError(t, os.MkdirAll(filepath.Dir(review), 0o700))
	require.NoError(t, os.Symlink(outside, review))
	// Scratch with no session metadata belongs to no known session.
	cacheWrite(t, filepath.Join(TempDir(f.sessions, "stray"), "file"), "x")
	ageTree(t, filepath.Join(f.sessions, "operations"), time.Now().Add(-30*24*time.Hour))

	out, err := PruneScratch(t.Context(), state, ScratchPolicy{OlderThan: time.Hour, Delete: true})
	require.NoError(t, err)
	assert.Zero(t, out.Removed)
	assert.FileExists(t, filepath.Join(outside, "keep"), "a linked scratch directory is never followed")
	assert.Equal(t, "missing session metadata", scratchItem(t, out, filepath.Join("sessions", "operations", "stray", TempDirName)).Reason)
	assert.FileExists(t, filepath.Join(TempDir(f.sessions, "stray"), "file"))

	_, err = PruneScratch(t.Context(), state, ScratchPolicy{})
	assert.Error(t, err, "an age is required")
}

func TestRemoveScratchStopsWhenTheSessionChanges(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for _, name := range []string{"a", "b", "c"} {
		cacheWrite(t, filepath.Join(dir, name), "12")
	}
	cacheWrite(t, filepath.Join(dir, cacheRoot, "keep"), "cache")
	f, err := os.Open(dir)
	require.NoError(t, err)
	defer f.Close()
	calls := 0
	since := time.Now()
	removed, err := removeScratch(f, since, func() bool { calls++; return calls <= 1 })
	require.ErrorIs(t, err, errScratchChanged)
	assert.Equal(t, int64(2), removed.bytes, "one entry goes before the change is seen")
	assert.True(t, removed.removed)
	left, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Len(t, left, 3)
	again, err := os.Open(dir)
	require.NoError(t, err)
	defer again.Close()
	removed, err = removeScratch(again, since, func() bool { return true })
	require.NoError(t, err)
	assert.Equal(t, int64(4), removed.bytes)
	assert.FileExists(t, filepath.Join(dir, cacheRoot, "keep"))
}

func TestRemoveScratchStopsAtADirectoryMovedIn(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	moved := filepath.Join(t.TempDir(), "project")
	cacheWrite(t, filepath.Join(moved, "src", "main.go"), "package main")
	old := time.Now().Add(-30 * 24 * time.Hour)
	ageTree(t, moved, old)
	since := time.Now()
	time.Sleep(20 * time.Millisecond)
	// Its files keep their times; only the directory's change time moves.
	require.NoError(t, os.Rename(moved, filepath.Join(dir, "project")))
	f, err := os.Open(dir)
	require.NoError(t, err)
	defer f.Close()
	_, err = removeScratch(f, since, func() bool { return true })
	require.ErrorIs(t, err, errScratchChanged)
	assert.FileExists(t, filepath.Join(dir, "project", "src", "main.go"))
}

func TestRemoveScratchReportsRemovalsWithoutBytes(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for _, name := range []string{"a", "b"} {
		require.NoError(t, os.Symlink("/nonexistent", filepath.Join(dir, name)))
	}
	f, err := os.Open(dir)
	require.NoError(t, err)
	defer f.Close()
	calls := 0
	removed, err := removeScratch(f, time.Now(), func() bool { calls++; return calls <= 1 })
	require.ErrorIs(t, err, errScratchChanged)
	assert.Zero(t, removed.bytes)
	assert.True(t, removed.removed, "a link went, so the session lost scratch")
}

func TestRemoveScratchStopsAtAFileChangedSinceTheMeasurement(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cacheWrite(t, filepath.Join(dir, "sub", "old"), "12")
	since := time.Now()
	time.Sleep(20 * time.Millisecond)
	// A process that outlived its session writes after the measurement,
	// with an old modification time, as an archive's extraction can.
	fresh := filepath.Join(dir, "sub", "fresh")
	cacheWrite(t, fresh, "new")
	old := time.Now().Add(-30 * 24 * time.Hour)
	require.NoError(t, os.Chtimes(fresh, old, old))
	f, err := os.Open(dir)
	require.NoError(t, err)
	defer f.Close()
	_, err = removeScratch(f, since, func() bool { return true })
	require.ErrorIs(t, err, errScratchChanged)
	assert.FileExists(t, fresh)
}

// scratchPass runs PruneScratch's discovery, lets change alter the store,
// and then applies the policy, as one invocation would across that change.
func scratchPass(t *testing.T, state string, policy ScratchPolicy, change func()) ScratchPrune {
	t.Helper()
	sessions, err := openPruneSessions(state)
	require.NoError(t, err)
	defer sessions.Close()
	idx, err := indexCaches(t.Context(), sessions)
	require.NoError(t, err)
	out := ScratchPrune{DryRun: !policy.Delete}
	require.NoError(t, out.discover(t.Context(), sessions, idx))
	change()
	require.NoError(t, out.apply(t.Context(), sessions, idx, policy, time.Now()))

	return out
}

func TestPruneScratchRevalidatesUnderTheLocks(t *testing.T) {
	t.Parallel()
	state := t.TempDir()
	outside := filepath.Join(t.TempDir(), "keep")
	cacheWrite(t, outside, "outside")
	f := scratchSession(t, state, "idle", 30*24*time.Hour, outside)
	temp := TempDir(f.sessions, "idle")
	policy := ScratchPolicy{OlderThan: 14 * 24 * time.Hour, Delete: true}
	rel := filepath.Join("sessions", "operations", "idle", TempDirName)

	out := scratchPass(t, state, policy, func() { cacheWrite(t, filepath.Join(temp, "fresh"), "new") })
	assert.Equal(t, cacheChanged, scratchItem(t, out, rel).Reason, "a file written after discovery")
	assert.FileExists(t, filepath.Join(temp, "fresh"))
	assert.FileExists(t, filepath.Join(temp, "bin", "app"))
	require.NoError(t, os.Remove(filepath.Join(temp, "fresh")))
	ageTree(t, temp, time.Now().Add(-30*24*time.Hour))

	// A file replaced by one of the same size, its old time kept, changes
	// only its change time.
	app := filepath.Join(temp, "bin", "app")
	out = scratchPass(t, state, policy, func() {
		before, err := os.Lstat(app)
		require.NoError(t, err)
		cacheWrite(t, app+".new", "HELLO")
		require.NoError(t, os.Chtimes(app+".new", before.ModTime(), before.ModTime()))
		require.NoError(t, os.Rename(app+".new", app))
		require.NoError(t, os.Chtimes(filepath.Dir(app), before.ModTime(), before.ModTime()))
	})
	assert.Equal(t, cacheChanged, scratchItem(t, out, rel).Reason, "a file replaced after discovery")
	assert.FileExists(t, app)

	// A session that names this one as its parent after discovery joins
	// its family, whose locks the cleanup must then hold too.
	out = scratchPass(t, state, policy, func() {
		old := time.Now().Add(-30 * 24 * time.Hour)
		require.NoError(t, writeSidecar(f.sessions, "child", Sidecar{Source: SourceRun, Parent: "idle", Created: old, LastActivity: old}))
	})
	assert.Equal(t, cacheChanged, scratchItem(t, out, rel).Reason, "a child that joined the family")
	assert.FileExists(t, filepath.Join(temp, "bin", "app"))
	assert.Zero(t, out.Removed)
}

func TestPruneScratchHardLinks(t *testing.T) {
	t.Parallel()
	state := t.TempDir()
	f := cacheSession(t, state, "linked", "", 30*24*time.Hour)
	temp := TempDir(f.sessions, "linked")
	cacheWrite(t, filepath.Join(temp, "nested", "a"), "hello")
	require.NoError(t, os.Link(filepath.Join(temp, "nested", "a"), filepath.Join(temp, "b")))
	ageTree(t, temp, time.Now().Add(-30*24*time.Hour))
	rel := filepath.Join("sessions", "operations", "linked", TempDirName)

	preview, err := PruneScratch(t.Context(), state, ScratchPolicy{OlderThan: time.Hour})
	require.NoError(t, err)
	assert.Equal(t, int64(5), scratchItem(t, preview, rel).Bytes, "a file with two links counts once")
	out, err := PruneScratch(t.Context(), state, ScratchPolicy{OlderThan: time.Hour, Delete: true})
	require.NoError(t, err)
	assert.Equal(t, int64(5), out.Removed, "removal counts it as the preview did")

	// A write through a hard link deep in old scratch is recent use.
	cacheWrite(t, filepath.Join(temp, "deep", "x"), "abc")
	require.NoError(t, os.Link(filepath.Join(temp, "deep", "x"), filepath.Join(temp, "y")))
	ageTree(t, temp, time.Now().Add(-30*24*time.Hour))
	now := time.Now()
	require.NoError(t, os.Chtimes(filepath.Join(temp, "deep", "x"), now, now))
	out, err = PruneScratch(t.Context(), state, ScratchPolicy{OlderThan: time.Hour, Delete: true})
	require.NoError(t, err)
	assert.Equal(t, cacheTooRecent, scratchItem(t, out, rel).Reason)
	assert.FileExists(t, filepath.Join(temp, "deep", "x"))
}

// TestPruneScratchKeepsTheCacheUnderAnyCase checks that the managed cache
// is recognized by identity: on a case-insensitive filesystem, as macOS's
// default, a cache root spelled UAH-CACHE is the one uah opens as
// uah-cache, and must stay.
func TestPruneScratchKeepsTheCacheUnderAnyCase(t *testing.T) {
	t.Parallel()
	state := t.TempDir()
	f := cacheSession(t, state, "cased", "", 30*24*time.Hour)
	temp := TempDir(f.sessions, "cased")
	require.NoError(t, os.Rename(filepath.Join(temp, cacheRoot), filepath.Join(temp, "UAH-CACHE")))
	if _, err := os.Stat(filepath.Join(temp, cacheRoot)); err != nil {
		t.Skip("the filesystem is case-sensitive")
	}
	cacheWrite(t, filepath.Join(temp, "scratch"), "abc")
	ageTree(t, temp, time.Now().Add(-30*24*time.Hour))

	out, err := PruneScratch(t.Context(), state, ScratchPolicy{OlderThan: time.Hour, Delete: true})
	require.NoError(t, err)
	assert.Equal(t, int64(3), out.Removed)
	assert.FileExists(t, filepath.Join(temp, "UAH-CACHE", goCacheName, filepath.Base(filepath.Dir(f.payload)), filepath.Base(f.payload)))
}

func TestScratchStopsAtAnotherFilesystem(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cacheWrite(t, filepath.Join(dir, "mounted", "file"), "abc")
	f, err := os.Open(dir)
	require.NoError(t, err)
	defer f.Close()
	info, err := f.Stat()
	require.NoError(t, err)
	other := diskID(info).device + 1
	var count scratchBytes
	var last time.Time
	_, err = measureScratchDir(t.Context(), f, other, diskIdentity{}, &count, &last)
	require.ErrorIs(t, err, errScratchMount)
	removal := scratchBytes{since: time.Now()}
	err = removeScratchEntry(f, "mounted", other, diskIdentity{}, &removal, func() bool { return true })
	require.ErrorIs(t, err, errScratchMount)
	assert.FileExists(t, filepath.Join(dir, "mounted", "file"))
}

// TestPruneScratchRetriesAfterAnInterruption checks that a cleanup that
// stopped part way, leaving its directories freshly modified, can run
// again at the same age, and that a scratch directory whose entries cannot
// be looked up keeps the managed cache.
func TestPruneScratchRetriesAfterAnInterruption(t *testing.T) {
	t.Parallel()
	state := t.TempDir()
	f := cacheSession(t, state, "stopped", "", 30*24*time.Hour)
	temp := TempDir(f.sessions, "stopped")
	cacheWrite(t, filepath.Join(temp, "tree", "a"), "abc")
	cacheWrite(t, filepath.Join(temp, "tree", "b"), "de")
	ageTree(t, temp, time.Now().Add(-30*24*time.Hour))
	require.NoError(t, os.Remove(filepath.Join(temp, "tree", "a"))) // as an interrupted cleanup did

	out, err := PruneScratch(t.Context(), state, ScratchPolicy{OlderThan: 14 * 24 * time.Hour, Delete: true})
	require.NoError(t, err)
	assert.Equal(t, int64(2), out.Removed, "%+v", out.Items)
	assert.NoDirExists(t, filepath.Join(temp, "tree"))

	cacheWrite(t, filepath.Join(temp, "more"), "x")
	ageTree(t, temp, time.Now().Add(-30*24*time.Hour))
	require.NoError(t, os.Chmod(temp, 0o600))
	t.Cleanup(func() { _ = os.Chmod(temp, 0o700) })
	out, err = PruneScratch(t.Context(), state, ScratchPolicy{OlderThan: 14 * 24 * time.Hour, Delete: true})
	require.NoError(t, err)
	require.NoError(t, os.Chmod(temp, 0o700))
	assert.Zero(t, out.Removed)
	assert.NotEmpty(t, scratchItem(t, out, filepath.Join("sessions", "operations", "stopped", TempDirName)).Reason)
	assert.FileExists(t, f.payload, "a cache that cannot be found is never taken for scratch")
	assert.FileExists(t, filepath.Join(temp, "more"))
}

func TestPruneScratchNotesEveryEmptiedTMPDIR(t *testing.T) {
	t.Parallel()
	state := t.TempDir()
	age := 30 * 24 * time.Hour
	old := time.Now().Add(-age)
	parent := cacheSession(t, state, "parent", "", age)
	cacheSession(t, state, "child", "parent", age)
	cacheSession(t, state, "reviewed", "", age)
	sessions := parent.sessions
	for _, dir := range []string{TempDir(sessions, "parent"), TempDir(sessions, "child"), ReviewTempDir(sessions, "reviewed")} {
		cacheWrite(t, filepath.Join(dir, "build", "app"), "hello")
		ageTree(t, dir, old)
	}

	out, err := PruneScratch(t.Context(), state, ScratchPolicy{OlderThan: time.Hour, Delete: true})
	require.NoError(t, err, "a note for the parent leaves the child's family current")
	assert.Equal(t, int64(15), out.Removed)
	assert.Len(t, scratchNotes(t, sessions, "parent"), 1)
	assert.Len(t, scratchNotes(t, sessions, "child"), 1)
	assert.Empty(t, scratchNotes(t, sessions, "reviewed"), "the reviewer's scratch is not the session's $TMPDIR")
}

func TestScratchNoteSkipsASessionThatOpened(t *testing.T) {
	t.Parallel()
	state := t.TempDir()
	sessions := filepath.Join(state, "sessions")
	old := time.Now().Add(-30 * 24 * time.Hour)
	require.NoError(t, writeSidecar(sessions, "nolease", Sidecar{Source: SourceRun, Created: old, LastActivity: old}))
	cacheWrite(t, filepath.Join(sessions, "nolease"+sessionFileSuffix), "{}\n")
	dir, err := openPruneSessions(state)
	require.NoError(t, err)
	defer dir.Close()
	idx, err := indexCaches(t.Context(), dir)
	require.NoError(t, err)
	locks, reason := idx.lockFamilyWith(dir, "nolease", true)
	defer locks.close()
	require.Empty(t, reason)
	// The session opens, which creates the lease the prune could not lock.
	use, err := beginCacheUse(sessions, "nolease", "")
	require.NoError(t, err)
	defer use.close()
	item := ScratchItem{Session: "nolease", scratch: TempDirName, took: true}
	require.NoError(t, item.note(dir, idx, &locks))
	assert.Equal(t, scratchOpened, item.Reason)
	assert.Empty(t, scratchNotes(t, sessions, "nolease"))

	item = ScratchItem{Session: "nolease", scratch: ReviewTempDirName, took: true}
	require.NoError(t, item.note(dir, idx, &locks))
	assert.Empty(t, item.Reason, "the reviewer's scratch needs no note")
}
