package session

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// ScratchPolicy selects the session scratch that `uah sessions prune
// --scratch` previews or deletes: the scratch directories of sessions idle
// for longer than OlderThan.
type ScratchPolicy struct {
	OlderThan time.Duration
	Delete    bool
}

// ScratchPrune reports apparent file lengths, as CachePrune does. Scratch
// is what a session's commands left in its scratch directories (TempDir and
// ReviewTempDir), less the managed Go cache (uah-cache), which
// `--caches` prunes. The directories themselves stay.
type ScratchPrune struct {
	DryRun   bool          `json:"dry_run"`
	Scratch  int64         `json:"scratch_bytes"`
	Selected int64         `json:"selected_bytes"`
	Removed  int64         `json:"removed_bytes"`
	Items    []ScratchItem `json:"scratch"`
}

// AttemptedDeletion reports whether cleanup reached removal for any
// scratch directory.
func (p ScratchPrune) AttemptedDeletion() bool {
	return slices.ContainsFunc(p.Items, func(s ScratchItem) bool {
		return s.Action == cacheDeleted || s.Action == cacheInterrupted
	})
}

// ScratchItem is one session's scratch directory under sessions/. LastUsed
// is the later of the session's last activity and the newest entry in the
// directory that is not a directory. Incomplete marks a lower bound on
// Bytes.
type ScratchItem struct {
	Session    string    `json:"session_id"`
	Path       string    `json:"path"`
	LastUsed   time.Time `json:"last_used,omitzero"`
	Bytes      int64     `json:"bytes"`
	Incomplete bool      `json:"incomplete,omitempty"`
	Action     string    `json:"action"`
	Reason     string    `json:"reason,omitempty"`
	Removed    int64     `json:"removed_bytes"`
	scratch    string
	took       bool        // a removal took an entry, also one with no bytes
	activity   time.Time   // the session family's activity at discovery
	tree       scratchTree // the scratch as discovery measured it
}

const (
	scratchWouldDelete = "would delete"
	scratchChanged     = "session changed during cleanup, rerun to inspect the rest"
)

// errScratchChanged stops a removal when a lock, lease, sidecar or
// transcript of the session's family appears or changes.
var errScratchChanged = errors.New(scratchChanged)

// errScratchMount stops a measurement or a removal at a directory on
// another filesystem, such as one a command mounted in its scratch: its
// files are not the session's to delete.
var errScratchMount = errors.New("a directory in the scratch is on another filesystem or mount, or its mount could not be checked")

// PruneScratch previews by default. It holds the same store lock as
// PruneCaches, and the family locks of each session it cleans for as long
// as it removes that session's scratch: an open session, a busy child or a
// background job keeps its scratch. A session last opened before leases
// existed has none; its missing lease and runner lock must stay missing
// until its cleanup ends.
func PruneScratch(ctx context.Context, stateDir string, policy ScratchPolicy) (ScratchPrune, error) {
	out := ScratchPrune{DryRun: !policy.Delete, Items: []ScratchItem{}}
	if stateDir == "" || policy.OlderThan <= 0 {
		return out, errors.New("scratch cleanup needs a state directory and a positive age")
	}
	at := time.Now()
	sessions, err := openPruneSessions(stateDir)
	if errors.Is(err, fs.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return out, fmt.Errorf("open session records: %w", err)
	}
	if err := lockCachePrune(sessions); err != nil {
		_ = sessions.Close()
		return out, fmt.Errorf("lock session store: %w", err)
	}
	defer closeCacheLock(sessions)
	index, err := indexCaches(ctx, sessions)
	if err != nil {
		return out, fmt.Errorf("index session families: %w", err)
	}
	if err := out.discover(ctx, sessions, index); err != nil {
		return out, fmt.Errorf("inspect session scratch: %w", err)
	}
	slices.SortFunc(out.Items, func(a, b ScratchItem) int {
		return cmp.Or(a.LastUsed.Compare(b.LastUsed), strings.Compare(a.Path, b.Path))
	})

	return out, out.apply(ctx, sessions, index, policy, at)
}

func (out *ScratchPrune) discover(ctx context.Context, sessions *os.File, idx cacheIndex) error {
	operations, err := openDiskChild(sessions, "operations", true)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer operations.Close()
	names, err := operations.Readdirnames(-1)
	if err != nil {
		return err
	}
	for _, id := range names {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !diskSessionID(id) {
			continue
		}
		op, err := openDiskChild(operations, id, true)
		if absentCachePath(err) {
			continue
		}
		if err != nil {
			out.Items = append(out.Items, ScratchItem{
				Session: id, Path: filepath.Join("sessions", "operations", id), Action: skipCache,
				Reason: "could not read the operation directory", Incomplete: true,
			})

			continue
		}
		for _, scratch := range ScratchDirNames() {
			if err := out.collect(ctx, sessions, idx, op, id, scratch); err != nil {
				_ = op.Close()
				return err
			}
		}
		_ = op.Close()
	}

	return ctx.Err()
}

func (out *ScratchPrune) collect(ctx context.Context, sessions *os.File, idx cacheIndex, op *os.File, id, scratch string) error {
	dir, err := openScratchIn(op, scratch)
	if absentCachePath(err) {
		return nil
	}
	item := ScratchItem{Session: id, Path: filepath.Join("sessions", "operations", id, scratch), Action: skipCache, scratch: scratch}
	if err != nil {
		item.Incomplete, item.Reason = true, "could not read the scratch directory"
		if errors.Is(err, errScratchMount) {
			item.Reason = errScratchMount.Error()
		}
		out.Items = append(out.Items, item)

		return nil
	}
	defer dir.Close()
	tree, err := measureScratch(ctx, dir)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err == nil && tree.entries == 0 {
		return nil // nothing to clean
	}
	item.tree, item.Bytes, item.LastUsed = tree, tree.bytes, tree.last
	switch {
	case errors.Is(err, errScratchMount):
		item.Incomplete, item.Reason = true, errScratchMount.Error()
	case err != nil:
		item.Incomplete, item.Reason = true, "could not measure all scratch"
	}
	locks, reason := idx.lockFamilyWith(sessions, id, true)
	locks.close()
	item.activity = locks.last
	if locks.last.After(item.LastUsed) {
		item.LastUsed = locks.last
	}
	item.Reason = cmp.Or(item.Reason, reason)
	out.Scratch += item.Bytes
	out.Items = append(out.Items, item)

	return nil
}

// scratchTree is what measureScratch found in a scratch directory: the
// directory's identity, its entries other than the managed cache, their
// bytes, and the newest modification time of every entry under it but
// directories, links and special files included.
type scratchTree struct {
	dir     diskIdentity
	entries int
	bytes   int64
	last    time.Time
	// changed is the newest change time (ctime) of an entry that is not
	// a directory. Unlike the modification time, no process can set it
	// back, so a file replaced by one of the same size and an older time
	// still changes it.
	changed time.Time
}

// same reports whether t and u describe the same directory as it was.
func (t scratchTree) same(u scratchTree) bool {
	return t.dir == u.dir && t.entries == u.entries && t.bytes == u.bytes && t.last.Equal(u.last) && t.changed.Equal(u.changed)
}

// scratchBytes counts the bytes of regular files, each file once however
// many links it has, the same way for a measurement and for a removal.
type scratchBytes struct {
	seen  map[diskIdentity]bool
	bytes int64
	// changed is the newest change time a measurement saw (scratchTree).
	changed time.Time
	// removed reports whether a removal took any entry, also one with
	// no bytes, such as a link or an empty directory.
	removed bool
	// since is when the removal's measurement began: an entry changed
	// since then, such as by a process that outlived its session, stops
	// the removal, a directory included, since one moved in holds
	// entries no measurement saw. A file whose other link it removed
	// changed too, by the removal.
	since time.Time
}

func (c *scratchBytes) add(id diskIdentity, size int64, linked bool) {
	if c.seen[id] {
		return
	}
	if linked {
		if c.seen == nil {
			c.seen = make(map[diskIdentity]bool)
		}
		c.seen[id] = true
	}
	c.bytes += size
}

// measureScratch measures the scratch directory without following links.
// A directory that is not the user's own is left alone.
func measureScratch(ctx context.Context, dir *os.File) (scratchTree, error) {
	info, err := dir.Stat()
	if err != nil {
		return scratchTree{}, err
	}
	if st, ok := info.Sys().(*syscall.Stat_t); !ok || st.Uid != uint32(os.Geteuid()) {
		return scratchTree{}, fs.ErrPermission
	}
	tree := scratchTree{dir: diskID(info)}
	skip, err := managedCacheID(dir)
	if err != nil {
		return tree, err
	}
	var count scratchBytes
	tree.entries, err = measureScratchDir(ctx, dir, tree.dir.device, skip, &count, &tree.last)
	tree.bytes, tree.changed = count.bytes, count.changed

	return tree, err
}

// managedCacheID is the identity of the managed cache root in the scratch
// directory dir, under whatever spelling of its name the filesystem
// matches, or the zero identity when it has none.
func managedCacheID(dir *os.File) (diskIdentity, error) {
	var st unix.Stat_t
	err := unix.Fstatat(int(dir.Fd()), cacheRoot, &st, unix.AT_SYMLINK_NOFOLLOW)
	runtime.KeepAlive(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return diskIdentity{}, nil
	}
	if err != nil {
		// Unknown: everything else would look like scratch.
		return diskIdentity{}, fmt.Errorf("find the managed cache: %w", err)
	}

	return diskIdentity{int64(st.Dev), st.Ino}, nil
}

// measureScratchDir counts the entries of dir, a directory on device,
// into count and last, recursively, leaving out the entry whose identity
// is skip, and returns how many it found directly in dir.
func measureScratchDir(ctx context.Context, dir *os.File, device int64, skip diskIdentity, count *scratchBytes, last *time.Time) (int, error) {
	infos, err := dir.Readdir(-1)
	if err != nil {
		return 0, err
	}
	entries := 0
	var errs []error
	for _, e := range infos {
		if err := ctx.Err(); err != nil {
			return entries, err
		}
		st, ok := e.Sys().(*syscall.Stat_t)
		if !ok {
			errs = append(errs, fs.ErrInvalid)
			continue
		}
		id := diskIdentity{int64(st.Dev), st.Ino}
		if skip != (diskIdentity{}) && id == skip {
			continue
		}
		entries++
		// A directory's time changes when an entry goes, as an
		// interrupted cleanup's do; only what is in it counts as use.
		if !e.IsDir() && e.ModTime().After(*last) {
			*last = e.ModTime()
		}
		if changed := statChanged(st); !e.IsDir() && changed.After(count.changed) {
			count.changed = changed
		}
		switch {
		case e.IsDir() && (id.device != device || crossesMount(dir, e.Name())):
			errs = append(errs, errScratchMount)
		case e.IsDir():
			child, err := openDiskChild(dir, e.Name(), true)
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				errs = append(errs, err)
				continue
			}
			_, err = measureScratchDir(ctx, child, device, diskIdentity{}, count, last)
			_ = child.Close()
			errs = append(errs, err)
		case e.Mode().IsRegular():
			count.add(id, e.Size(), st.Nlink > 1)
		}
	}

	return entries, errors.Join(errs...)
}

func (out *ScratchPrune) apply(ctx context.Context, sessions *os.File, idx cacheIndex, policy ScratchPolicy, at time.Time) error {
	var errs []error
	for i := range out.Items {
		if err := ctx.Err(); err != nil {
			errs = append(errs, err)

			break
		}
		item := &out.Items[i]
		switch {
		case item.Reason != "":
			continue
		case !item.LastUsed.Before(at.Add(-policy.OlderThan)):
			item.Action, item.Reason = cacheKeep, cacheTooRecent
		default:
			err := item.clean(ctx, sessions, idx, policy.Delete, at.Add(-policy.OlderThan))
			out.Removed += item.Removed
			if item.Action == scratchWouldDelete || item.Action == cacheDeleted || item.Action == cacheInterrupted {
				out.Selected += item.Bytes
			}
			if err != nil {
				errs = append(errs, fmt.Errorf("cleaning scratch for %s: %w", item.Session, err))
			}
		}
	}

	return errors.Join(errs...)
}

// noteScratchEmptied holds a note for the session's next run, while its
// family is locked, after a removal took anything from its $TMPDIR
// (TempDirName, not the reviewer's), so the agent learns that the files
// it kept there are gone (Sidecar.holdScratchNote). The note changes the
// sidecar, whose new stamp it takes into the index, so the next lock of
// the family, for the session's other scratch or a relative's, finds it
// current.
func noteScratchEmptied(sessions *os.File, idx cacheIndex, id string, at time.Time) error {
	err := updateSidecar(sessions.Name(), id, func(sc *Sidecar) bool {
		sc.holdScratchNote(at)

		return true
	})
	if err != nil {
		return err
	}
	stamp, err := recordStamp(sessions, id+sidecarSuffix)
	if err != nil {
		return err
	}
	sc := idx.sidecars[id]
	sc.stamp = stamp
	idx.sidecars[id] = sc

	return nil
}

// clean locks the session's family again, checks that the family and the
// scratch are as discovery found them, and removes the scratch while it
// holds the locks, checking them again before each entry (current).
func (item *ScratchItem) clean(ctx context.Context, sessions *os.File, idx cacheIndex, remove bool, cutoff time.Time) error {
	locks, reason := idx.lockFamilyWith(sessions, item.Session, true)
	defer locks.close()
	item.Reason = cmp.Or(reason, cacheChanged)
	if reason != "" || locks.last.After(item.activity) {
		return nil
	}
	current := scratchCurrent(ctx, sessions, idx, item.Session, &locks)
	dir, since, ok := item.reopen(ctx, sessions, cutoff)
	if !ok {
		return nil
	}
	defer dir.Close()
	if !current() {
		return nil
	}
	item.Action, item.Reason = scratchWouldDelete, ""
	if !remove {
		return nil
	}
	removed, err := removeScratch(dir, since, current)
	item.Removed, item.took, item.Action = removed.bytes, removed.removed, cacheDeleted
	switch {
	case errors.Is(err, errScratchChanged) && ctx.Err() == nil:
		item.Action, item.Reason, err = cacheInterrupted, scratchChanged, nil
	case err != nil:
		item.Action, item.Reason, err = cacheInterrupted, "rerun to inspect the remaining scratch", cmp.Or(ctx.Err(), err)
	}
	if nerr := item.note(sessions, idx, &locks); nerr != nil {
		err = errors.Join(err, fmt.Errorf("failed to note the emptied $TMPDIR: %w", nerr))
	}

	return err
}

// scratchOpened is the reason for a removal whose session opened, such
// as one without a lease to lock, before its note was kept.
const scratchOpened = "the session opened during cleanup; it was not told that its $TMPDIR was emptied"

// note keeps the note for a removal that took anything from the
// session's $TMPDIR, under the removal's locks: a leased session cannot
// open before it. A session without a lease can, by creating one, which
// the guards see: then the session and the note would both rewrite its
// sidecar, so it keeps no note and says so.
func (item *ScratchItem) note(sessions *os.File, idx cacheIndex, locks *cacheLocks) error {
	if !item.took || item.scratch != TempDirName {
		return nil
	}
	if !locks.guardsCurrent(sessions) {
		item.Reason = scratchOpened

		return nil
	}

	return noteScratchEmptied(sessions, idx, item.Session, time.Now())
}

// reopen opens the scratch directory again under the family's locks and
// measures it: it must be the directory discovery measured, as it was,
// and still older than cutoff. A detached process can still write it,
// so it also returns when the measurement began: the removal stops at an
// entry changed since then (scratchBytes.since).
func (item *ScratchItem) reopen(ctx context.Context, sessions *os.File, cutoff time.Time) (*os.File, time.Time, bool) {
	since := time.Now()
	dir, err := openScratch(sessions, item.Session, item.scratch)
	if err != nil {
		return nil, since, false
	}
	tree, err := measureScratch(ctx, dir)
	_ = dir.Close()
	if err != nil || !tree.same(item.tree) {
		return nil, since, false
	}
	if !tree.last.Before(cutoff) {
		item.Reason = cacheTooRecent
		return nil, since, false
	}
	// A fresh descriptor reads the directory from its start.
	dir, err = openScratch(sessions, item.Session, item.scratch)
	if err != nil {
		return nil, since, false
	}
	if info, err := dir.Stat(); err != nil || diskID(info) != tree.dir {
		_ = dir.Close()
		return nil, since, false
	}

	return dir, since, true
}

// scratchRecheck is how often a removal checks the whole store, not only
// the family's own names, for a session that joined the family.
const scratchRecheck = 200 * time.Millisecond

// scratchCurrent reports whether the family is as its locks found it:
// every guarded name, on each call, and the family graph, the store and
// its registrations (cacheIndex.locksCurrent) on the first call and then
// at most every scratchRecheck.
func scratchCurrent(ctx context.Context, sessions *os.File, idx cacheIndex, id string, locks *cacheLocks) func() bool {
	var checked time.Time
	return func() bool {
		if ctx.Err() != nil || !locks.guardsCurrent(sessions) {
			return false
		}
		if !checked.IsZero() && time.Since(checked) < scratchRecheck {
			return true
		}
		fresh, err := openCacheSessions(sessions.Name())
		if err != nil {
			return false
		}
		defer fresh.Close()
		if !idx.locksCurrent(ctx, fresh, id, locks) {
			return false
		}
		checked = time.Now()

		return true
	}
}

// guardsCurrent reports whether every lock, lease, sidecar and transcript
// the family's locks guard is as it was when they were taken, and each
// missing one is still missing.
func (l *cacheLocks) guardsCurrent(sessions *os.File) bool {
	for name, before := range l.guards {
		now, err := recordStamp(sessions, name)
		if before == (cacheRecordStamp{}) && errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil || now != before {
			return false
		}
	}

	return true
}

// openScratch opens operations/<id>/<scratch> beneath the open sessions
// directory without following a link.
func openScratch(sessions *os.File, id, scratch string) (*os.File, error) {
	operations, err := openDiskChild(sessions, "operations", true)
	if err != nil {
		return nil, err
	}
	defer operations.Close()
	op, err := openDiskChild(operations, id, true)
	if err != nil {
		return nil, err
	}
	defer op.Close()

	return openScratchIn(op, scratch)
}

// openScratchIn opens the scratch directory in the operation directory op
// without following a link. A scratch directory on another filesystem
// than op, such as a mount at it, is refused (errScratchMount).
func openScratchIn(op *os.File, scratch string) (*os.File, error) {
	dir, err := openDiskChild(op, scratch, true)
	if err != nil {
		return nil, err
	}
	parent, perr := op.Stat()
	info, err := dir.Stat()
	switch {
	case perr != nil || err != nil:
		err = cmp.Or(perr, err)
	case diskID(parent).device != diskID(info).device || crossesMount(op, scratch):
		err = errScratchMount
	default:
		return dir, nil
	}
	_ = dir.Close()

	return nil, err
}

// removeScratch removes every entry of the scratch directory but the
// managed cache, and returns the bytes of the regular files it unlinked,
// counted as measureScratch counts them. It never follows a link, and it
// stops when current reports a change.
func removeScratch(dir *os.File, since time.Time, current func() bool) (scratchBytes, error) {
	count := scratchBytes{since: since}
	var st unix.Stat_t
	if err := unix.Fstat(int(dir.Fd()), &st); err != nil {
		return count, err
	}
	runtime.KeepAlive(dir)
	if err := searchable(dir, st); err != nil {
		return count, err
	}
	skip, err := managedCacheID(dir)
	if err != nil {
		return count, err
	}
	err = removeDirEntries(dir, st, skip, &count, current)

	return count, err
}

func removeScratchEntry(parent *os.File, name string, device int64, skip diskIdentity, count *scratchBytes, current func() bool) error {
	fd := int(parent.Fd())
	defer runtime.KeepAlive(parent)
	var st unix.Stat_t
	if err := unix.Fstatat(fd, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return ignoreGone(err)
	}
	id := diskIdentity{int64(st.Dev), st.Ino}
	if skip != (diskIdentity{}) && id == skip {
		return nil
	}
	if !current() {
		return errScratchChanged
	}
	// current can take a while: look again just before the removal.
	before := st
	if err := unix.Fstatat(fd, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return ignoreGone(err)
	}
	if st.Dev != before.Dev || st.Ino != before.Ino {
		return errScratchChanged
	}
	// A directory too: one moved in holds entries no measurement saw.
	if !count.seen[id] && !time.Unix(st.Ctim.Unix()).Before(count.since) {
		return errScratchChanged // new or changed since the scratch was measured
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR {
		if err := unix.Unlinkat(fd, name, 0); err != nil {
			return ignoreGone(err)
		}
		count.removed = true
		if st.Mode&unix.S_IFMT == unix.S_IFREG {
			count.add(id, st.Size, st.Nlink > 1)
		}

		return nil
	}
	if id.device != device || crossesMount(parent, name) {
		return errScratchMount
	}
	child, err := openDiskChild(parent, name, true)
	if err != nil {
		return ignoreGone(err)
	}
	err = removeDirEntries(child, st, diskIdentity{}, count, current)
	_ = child.Close()
	if err != nil {
		return err
	}

	if err := unix.Unlinkat(fd, name, unix.AT_REMOVEDIR); err != nil {
		return ignoreGone(err)
	}
	count.removed = true

	return nil
}

// removeDirEntries empties the directory child but its entry whose
// identity is skip, if any. Child must be the directory stat described;
// it is made writable first, since a read-only tree, such as a Go module
// cache, cannot be emptied otherwise.
func removeDirEntries(child *os.File, st unix.Stat_t, skip diskIdentity, count *scratchBytes, current func() bool) error {
	var now unix.Stat_t
	if err := unix.Fstat(int(child.Fd()), &now); err != nil {
		return err
	}
	if now.Dev != st.Dev || now.Ino != st.Ino {
		return errScratchChanged
	}
	if err := searchable(child, now); err != nil {
		return err
	}
	runtime.KeepAlive(child)
	names, err := child.Readdirnames(-1)
	if err != nil {
		return err
	}
	for _, name := range names {
		if err := removeScratchEntry(child, name, int64(st.Dev), skip, count, current); err != nil {
			return err
		}
	}

	return nil
}

// searchable gives the user read, write and search permission on dir,
// whose mode st holds, when it lacks one.
func searchable(dir *os.File, st unix.Stat_t) error {
	if st.Mode&0o700 == 0o700 {
		return nil
	}

	return dir.Chmod(fs.FileMode(st.Mode&0o777) | 0o700)
}

// ignoreGone treats an entry that is already gone as removed.
func ignoreGone(err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}

	return err
}
