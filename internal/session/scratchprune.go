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
	"strconv"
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
// `--caches` prunes. The directories themselves stay. A cleanup moves the
// scratch aside under the session's locks and deletes it after them; the
// next cleanup finishes an aside directory one left behind.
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

// ScratchItem is one session's scratch directory under sessions/, or an
// aside directory a cleanup left. LastUsed is the later of the session's
// last activity and the newest entry in the directory that is not a
// directory. Incomplete marks a lower bound on Bytes.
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
	aside      string    // the aside directory to delete, in operations/<Session>
	took       bool      // the cleanup moved an entry, also one with no bytes
	activity   time.Time // the session family's activity at discovery
}

const (
	scratchWouldDelete = "would delete"
	// scratchAside is between a scratch directory's name and a number in
	// the name of the directory a cleanup moves its entries to.
	scratchAside = ".pruned-"
)

// errScratchMount stops a measurement or a removal at a directory on
// another filesystem, such as one a command mounted in its scratch: its
// files are not the session's to delete. A mount of the same filesystem
// (a bind mount) needs root, and is not looked for.
var errScratchMount = errors.New("a directory in the scratch is on another filesystem")

// PruneScratch previews by default. It holds the same store lock as
// PruneCaches throughout, and the family locks of each session it cleans
// while it moves that session's scratch aside: an open session, a busy
// child or a background job keeps its scratch. A session last opened
// before leases existed has none; its missing lease and runner lock must
// stay missing until the move ends. A process that outlived its session
// and still writes a file it opened writes into a file being deleted.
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
	defer closeLocked(sessions)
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
		err = out.collectOperation(ctx, sessions, idx, op, id)
		_ = op.Close()
		if err != nil {
			return err
		}
	}

	return ctx.Err()
}

// collectOperation lists the session's scratch directories and the aside
// directories an earlier cleanup left in its operation directory op.
func (out *ScratchPrune) collectOperation(ctx context.Context, sessions *os.File, idx cacheIndex, op *os.File, id string) error {
	for _, scratch := range ScratchDirNames() {
		if err := out.collect(ctx, sessions, idx, op, id, scratch); err != nil {
			return err
		}
	}
	names, err := op.Readdirnames(-1)
	if err != nil {
		return nil //nolint:nilerr // the scratch directories were read; a leftover waits for the next cleanup
	}
	for _, name := range names {
		if !scratchAsideName(name) {
			continue
		}
		item := ScratchItem{Session: id, Path: filepath.Join("sessions", "operations", id, name), Action: skipCache, aside: name}
		dir, err := openScratchIn(op, name)
		if err != nil {
			continue // not a directory of the user's on this filesystem: not one a cleanup made
		}
		count, err := measureScratch(ctx, dir, false)
		_ = dir.Close()
		item.Bytes, item.LastUsed = count.bytes, count.last
		if err != nil {
			item.Incomplete, item.Reason = true, "could not measure all scratch"
		}
		out.Scratch += item.Bytes
		out.Items = append(out.Items, item)
	}

	return ctx.Err()
}

// scratchAsideName reports whether name is one moveAside gives.
func scratchAsideName(name string) bool {
	for _, scratch := range ScratchDirNames() {
		if n, ok := strings.CutPrefix(name, scratch+scratchAside); ok && n != "" && strings.Trim(n, "0123456789abcdefghijklmnopqrstuvwxyz") == "" {
			return true
		}
	}

	return false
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
	count, err := measureScratch(ctx, dir, true)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err == nil && count.entries == 0 {
		return nil // nothing to clean
	}
	item.Bytes, item.LastUsed = count.bytes, count.last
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

// scratchCount is what a walk of scratch found: its entries, the bytes of
// its regular files, each file once however many links it has, and the
// newest modification time of an entry that is not a directory.
type scratchCount struct {
	seen    map[diskIdentity]bool
	entries int
	bytes   int64
	last    time.Time
}

func (c *scratchCount) add(id diskIdentity, size int64, linked bool) {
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

// measureScratch measures the directory, which must be the user's own,
// but, for a scratch directory (cache), its managed cache.
func measureScratch(ctx context.Context, dir *os.File, cache bool) (scratchCount, error) {
	var count scratchCount
	info, err := dir.Stat()
	if err != nil {
		return count, err
	}
	if st, ok := info.Sys().(*syscall.Stat_t); !ok || st.Uid != uint32(os.Geteuid()) {
		return count, fs.ErrPermission
	}
	var skip diskIdentity
	if cache {
		if skip, err = managedCacheID(dir); err != nil {
			return count, err
		}
	}

	return count, count.walkDir(ctx, dir, diskID(info).device, skip, false)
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

// removeAll deletes everything in dir, counting the bytes that went.
func (c *scratchCount) removeAll(ctx context.Context, dir *os.File) error {
	info, err := dir.Stat()
	if err != nil {
		return err
	}

	return c.walkDir(ctx, dir, diskID(info).device, diskIdentity{}, true)
}

// walkDir counts the entries of dir, a directory on device, recursively,
// leaving out the entry whose identity is skip; with remove, it deletes
// them, making each directory writable first, since a read-only tree, such
// as a Go module cache, cannot be emptied otherwise. It never follows a
// link, and it neither enters nor deletes a directory on another device.
func (c *scratchCount) walkDir(ctx context.Context, dir *os.File, device int64, skip diskIdentity, remove bool) error {
	if remove {
		if err := writable(dir); err != nil {
			return err
		}
	}
	infos, err := dir.Readdir(-1)
	if err != nil {
		return err
	}
	var errs []error
	for _, e := range infos {
		if err := ctx.Err(); err != nil {
			return err
		}
		errs = append(errs, c.entry(ctx, dir, e, device, skip, remove))
	}

	return errors.Join(errs...)
}

// entry counts, or with remove deletes, the entry e of dir (walkDir).
func (c *scratchCount) entry(ctx context.Context, dir *os.File, e fs.FileInfo, device int64, skip diskIdentity, remove bool) error {
	st, ok := e.Sys().(*syscall.Stat_t)
	if !ok {
		return fs.ErrInvalid
	}
	id := diskIdentity{int64(st.Dev), st.Ino}
	if skip != (diskIdentity{}) && id == skip {
		return nil
	}
	c.entries++
	// A directory's time changes when an entry goes; only what is in it
	// counts as use.
	if !e.IsDir() && e.ModTime().After(c.last) {
		c.last = e.ModTime()
	}
	switch {
	case e.IsDir() && id.device != device:
		return errScratchMount
	case e.IsDir():
		child, err := openDiskChild(dir, e.Name(), true)
		if err != nil {
			return ignoreGone(err)
		}
		err = c.walkDir(ctx, child, device, diskIdentity{}, remove)
		_ = child.Close()
		if err != nil {
			return err
		}
	case !remove && e.Mode().IsRegular():
		c.add(id, e.Size(), st.Nlink > 1)
	}
	if !remove {
		return nil
	}
	if err := removeEntry(dir, e.Name(), e.IsDir()); err != nil {
		return err
	}
	if e.Mode().IsRegular() {
		c.add(id, e.Size(), st.Nlink > 1) // only what went
	}

	return nil
}

// sameDir reports whether a and b are the same directory.
func sameDir(a, b *os.File) bool {
	ai, aerr := a.Stat()
	bi, berr := b.Stat()

	return aerr == nil && berr == nil && diskID(ai) == diskID(bi)
}

// writable gives the user read, write and search permission on dir when
// it lacks one.
func writable(dir *os.File) error {
	info, err := dir.Stat()
	if err != nil || info.Mode().Perm()&0o700 == 0o700 {
		return err
	}

	return dir.Chmod(info.Mode().Perm() | 0o700)
}

// removeEntry unlinks the entry name of dir, a directory when dir is set.
func removeEntry(dir *os.File, name string, directory bool) error {
	flags := 0
	if directory {
		flags = unix.AT_REMOVEDIR
	}
	err := unix.Unlinkat(int(dir.Fd()), name, flags)
	runtime.KeepAlive(dir)

	return ignoreGone(err)
}

func (out *ScratchPrune) apply(ctx context.Context, sessions *os.File, idx cacheIndex, policy ScratchPolicy, at time.Time) error {
	var errs []error
	for i := range out.Items {
		if err := ctx.Err(); err != nil {
			errs = append(errs, err)

			break
		}
		item := &out.Items[i]
		var err error
		switch {
		case item.Reason != "":
			continue
		case !item.LastUsed.Before(at.Add(-policy.OlderThan)):
			item.Action, item.Reason = cacheKeep, cacheTooRecent
			continue
		case item.scratch == "":
			// An aside directory an earlier cleanup left: no session uses it.
			item.Action = scratchWouldDelete
			if policy.Delete {
				err = item.removeAside(ctx, sessions, at.Add(-policy.OlderThan))
			}
		default:
			err = item.clean(ctx, sessions, idx, policy.Delete, at.Add(-policy.OlderThan))
		}
		out.Removed += item.Removed
		if item.Action == scratchWouldDelete || item.Action == cacheDeleted || item.Action == cacheInterrupted {
			out.Selected += item.Bytes
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("cleaning scratch for %s: %w", item.Session, err))
		}
	}

	return errors.Join(errs...)
}

// noteScratchEmptied holds a note for the session's next run, while its
// family is locked, after a cleanup took anything from its $TMPDIR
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
	stamp, err := childStamp(sessions, id+sidecarSuffix)
	if err != nil {
		return err
	}
	sc := idx.sidecars[id]
	sc.stamp = stamp
	idx.sidecars[id] = sc

	return nil
}

// clean locks the session's family again, checks that the family is as
// discovery found it, moves the scratch aside and notes it while it holds
// the locks, and deletes the aside directory after them.
func (item *ScratchItem) clean(ctx context.Context, sessions *os.File, idx cacheIndex, remove bool, cutoff time.Time) error {
	locks, reason := idx.lockFamilyWith(sessions, item.Session, true)
	item.Reason = cmp.Or(reason, cacheChanged)
	if reason != "" || locks.last.After(item.activity) || !familyCurrent(ctx, sessions, idx, item.Session, &locks) {
		locks.close()
		return nil
	}
	item.Action, item.Reason = scratchWouldDelete, ""
	if !remove {
		locks.close()
		return nil
	}
	item.Action = cacheDeleted
	err := item.moveAside(ctx, sessions, &locks)
	if err != nil {
		item.Action, item.Reason = cacheInterrupted, "could not move all scratch aside; rerun to inspect it"
	}
	if nerr := item.note(sessions, idx, &locks); nerr != nil {
		err = errors.Join(err, fmt.Errorf("failed to note the emptied $TMPDIR: %w", nerr))
	}
	locks.close()
	if item.aside != "" {
		err = errors.Join(err, item.removeAside(ctx, sessions, cutoff))
	}

	return err
}

// moveAside makes the directory <scratch>.pruned-<n> beside the scratch
// directory and renames each entry of the scratch but the managed cache
// into it. An entry that cannot be renamed, such as a mount point, stays.
// It stops when a guarded name changes, such as when a session without a
// lease to lock opens.
func (item *ScratchItem) moveAside(ctx context.Context, sessions *os.File, locks *cacheLocks) error {
	op, err := openOperation(sessions, item.Session)
	if err != nil {
		return err
	}
	defer op.Close()
	dir, err := openScratchIn(op, item.scratch)
	if err != nil {
		return err
	}
	defer dir.Close()
	skip, err := managedCacheID(dir)
	if err != nil {
		return err
	}
	names, err := dir.Readdirnames(-1)
	if err != nil {
		return err
	}
	// Renaming an entry needs write permission on the scratch directory.
	if err := writable(dir); err != nil {
		return err
	}
	name := item.scratch + scratchAside + strconv.FormatInt(time.Now().UnixNano(), 36)
	if err := unix.Mkdirat(int(op.Fd()), name, 0o700); err != nil {
		return err
	}
	item.aside = name
	aside, err := openDiskChild(op, name, true)
	if err != nil {
		return err
	}
	defer aside.Close()
	stayed := 0
	for _, entry := range names {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !locks.guardsCurrent(sessions) {
			return errors.New("the session changed during cleanup")
		}
		var st unix.Stat_t
		if err := unix.Fstatat(int(dir.Fd()), entry, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
			continue
		}
		if skip != (diskIdentity{}) && (diskIdentity{int64(st.Dev), st.Ino}) == skip {
			continue
		}
		if err := unix.Renameat(int(dir.Fd()), entry, int(aside.Fd()), entry); err != nil {
			stayed++
			continue
		}
		item.took = true
	}
	runtime.KeepAlive(dir)
	runtime.KeepAlive(aside)
	if stayed > 0 {
		item.Reason = strconv.Itoa(stayed) + " entries could not be moved and stay"
	}

	return nil
}

// removeAside deletes the aside directory and counts what went. An aside
// directory that holds a file modified since cutoff, such as one a process
// wrote after discovery and before the move, is kept, and so is its file.
func (item *ScratchItem) removeAside(ctx context.Context, sessions *os.File, cutoff time.Time) error {
	op, err := openOperation(sessions, item.Session)
	if err != nil {
		return err
	}
	defer op.Close()
	dir, err := openScratchIn(op, item.aside)
	if err != nil {
		return err
	}
	defer dir.Close()
	if seen, err := measureScratch(ctx, dir, false); err != nil || !seen.last.Before(cutoff) {
		item.Action, item.Reason = cacheKeep, "moved to "+item.aside+" and kept: it holds a file newer than the cutoff, or one that could not be measured"
		return nil
	}
	// A fresh descriptor reads the directory from its start; it must be the
	// directory just measured.
	again, err := openScratchIn(op, item.aside)
	if err != nil {
		return err
	}
	if !sameDir(dir, again) {
		_ = again.Close()
		item.Action, item.Reason = cacheInterrupted, "the aside directory was replaced"
		return nil
	}
	var count scratchCount
	err = count.removeAll(ctx, again)
	_ = again.Close()
	item.Removed, item.Action = count.bytes, cacheDeleted
	if err == nil {
		err = removeEntry(op, item.aside, true)
	}
	if err != nil {
		item.Action, item.Reason = cacheInterrupted, "part of the scratch stays in "+item.aside+"; a later cleanup deletes it"
		if errors.Is(err, errScratchMount) {
			return nil
		}
	}

	return err
}

// scratchOpened is the reason for a cleanup whose session opened, such
// as one without a lease to lock, before its note was kept.
const scratchOpened = "the session opened during cleanup; it was not told that its $TMPDIR was emptied"

// note keeps the note for a cleanup that took anything from the
// session's $TMPDIR, under the cleanup's locks: a leased session cannot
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

// familyCurrent reports whether the family is as its locks found it:
// every guarded name, the family graph, the store and its registrations
// (cacheIndex.locksCurrent).
func familyCurrent(ctx context.Context, sessions *os.File, idx cacheIndex, id string, locks *cacheLocks) bool {
	if ctx.Err() != nil || !locks.guardsCurrent(sessions) {
		return false
	}
	fresh, err := openCacheSessions(sessions.Name())
	if err != nil {
		return false
	}
	defer fresh.Close()

	return idx.locksCurrent(ctx, fresh, id, locks)
}

// guardsCurrent reports whether every lock, lease, sidecar and transcript
// the family's locks guard is as it was when they were taken, and each
// missing one is still missing.
func (l *cacheLocks) guardsCurrent(sessions *os.File) bool {
	for name, before := range l.guards {
		now, err := childStamp(sessions, name)
		if before == (diskStamp{}) && errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil || now != before {
			return false
		}
	}

	return true
}

// openOperation opens operations/<id> beneath the open sessions directory
// without following a link.
func openOperation(sessions *os.File, id string) (*os.File, error) {
	operations, err := openDiskChild(sessions, "operations", true)
	if err != nil {
		return nil, err
	}
	defer operations.Close()

	return openDiskChild(operations, id, true)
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
	case diskID(parent).device != diskID(info).device:
		err = errScratchMount
	default:
		return dir, nil
	}
	_ = dir.Close()

	return nil, err
}

// ignoreGone treats an entry that is already gone as removed.
func ignoreGone(err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}

	return err
}
