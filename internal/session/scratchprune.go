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
	activity   time.Time // the session family's activity at discovery
}

const (
	scratchWouldDelete = "would delete"
	scratchChanged     = "session changed during cleanup, rerun to inspect the rest"
)

// errScratchChanged stops a removal when a lock, lease, sidecar or
// transcript of the session's family appears or changes.
var errScratchChanged = errors.New(scratchChanged)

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
	dir, err := openDiskChild(op, scratch, true)
	if absentCachePath(err) {
		return nil
	}
	item := ScratchItem{Session: id, Path: filepath.Join("sessions", "operations", id, scratch), Action: skipCache, scratch: scratch}
	if err != nil {
		item.Incomplete, item.Reason = true, "could not read the scratch directory"
		out.Items = append(out.Items, item)

		return nil
	}
	defer dir.Close()
	entries, err := measureScratch(ctx, dir, &item)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err == nil && entries == 0 {
		return nil // nothing to clean
	}
	if err != nil {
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

// measureScratch counts the scratch directory's entries other than the
// managed cache, their bytes and their newest modification time, the
// directory's own included, into item, without following links. A
// directory that is not the user's own is left alone.
func measureScratch(ctx context.Context, dir *os.File, item *ScratchItem) (int, error) {
	info, err := dir.Stat()
	if err != nil {
		return 0, err
	}
	if st, ok := info.Sys().(*syscall.Stat_t); !ok || st.Uid != uint32(os.Geteuid()) {
		return 0, fs.ErrPermission
	}
	item.LastUsed = info.ModTime()
	infos, err := dir.Readdir(-1)
	if err != nil {
		return 0, err
	}
	w := diskWalker{}
	entries := 0
	var errs []error
	for _, e := range infos {
		if e.Name() == cacheRoot {
			continue
		}
		entries++
		last := e.ModTime()
		switch {
		case e.IsDir():
			n, mtime, err := w.measure(ctx, diskFile{e, dir})
			item.Bytes += n
			last = mtime
			errs = append(errs, err)
		case e.Mode().IsRegular() && !linked(e):
			item.Bytes += e.Size()
		}
		if last.After(item.LastUsed) {
			item.LastUsed = last
		}
	}

	return entries, errors.Join(errs...)
}

func (out *ScratchPrune) apply(ctx context.Context, sessions *os.File, idx cacheIndex, policy ScratchPolicy, at time.Time) error {
	var errs []error
	for i := range out.Items {
		if err := ctx.Err(); err != nil {
			return err
		}
		item := &out.Items[i]
		switch {
		case item.Reason != "":
			continue
		case !item.LastUsed.Before(at.Add(-policy.OlderThan)):
			item.Action, item.Reason = cacheKeep, cacheTooRecent
		default:
			err := item.clean(ctx, sessions, idx, policy.Delete)
			out.Removed += item.Removed
			if item.Action == scratchWouldDelete || item.Action == cacheDeleted || item.Action == cacheInterrupted {
				out.Selected += item.Bytes
			}
			if err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				errs = append(errs, fmt.Errorf("cleaning scratch for %s: %w", item.Session, err))
			}
		}
	}

	return errors.Join(errs...)
}

// clean locks the session's family again, checks that nothing changed
// since discovery, and removes the scratch while it holds the locks,
// checking them again before each entry.
func (item *ScratchItem) clean(ctx context.Context, sessions *os.File, idx cacheIndex, remove bool) error {
	locks, reason := idx.lockFamilyWith(sessions, item.Session, true)
	defer locks.close()
	item.Reason = cmp.Or(reason, cacheChanged)
	current := func() bool { return ctx.Err() == nil && locks.guardsCurrent(sessions) }
	if reason != "" || locks.last.After(item.activity) || !current() {
		return nil
	}
	dir, err := openScratch(sessions, item.Session, item.scratch)
	if err != nil {
		return nil //nolint:nilerr // a scratch directory replaced since discovery is skipped
	}
	defer dir.Close()
	item.Action, item.Reason = scratchWouldDelete, ""
	if !remove {
		return nil
	}
	removed, err := removeScratch(dir, current)
	item.Removed, item.Action = removed, cacheDeleted
	switch {
	case errors.Is(err, errScratchChanged) && ctx.Err() == nil:
		item.Action, item.Reason = cacheInterrupted, scratchChanged

		return nil
	case err != nil:
		item.Action, item.Reason = cacheInterrupted, "rerun to inspect the remaining scratch"

		return cmp.Or(ctx.Err(), err)
	}

	return nil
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

	return openDiskChild(op, scratch, true)
}

// removeScratch removes every entry of the scratch directory but the
// managed cache, and returns the bytes of the regular files it unlinked
// that had no other link. It never follows a link, and it stops when
// current reports a change.
func removeScratch(dir *os.File, current func() bool) (int64, error) {
	var st unix.Stat_t
	if err := unix.Fstat(int(dir.Fd()), &st); err != nil {
		return 0, err
	}
	runtime.KeepAlive(dir)

	return removeDirEntries(dir, st, cacheRoot, current)
}

func removeScratchEntry(parent *os.File, name string, current func() bool) (int64, error) {
	if !current() {
		return 0, errScratchChanged
	}
	fd := int(parent.Fd())
	defer runtime.KeepAlive(parent)
	var st unix.Stat_t
	if err := unix.Fstatat(fd, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return 0, ignoreGone(err)
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR {
		if err := unix.Unlinkat(fd, name, 0); err != nil {
			return 0, ignoreGone(err)
		}
		if st.Mode&unix.S_IFMT == unix.S_IFREG && st.Nlink == 1 {
			return st.Size, nil
		}

		return 0, nil
	}
	child, err := openDiskChild(parent, name, true)
	if err != nil {
		return 0, ignoreGone(err)
	}
	removed, err := removeDirEntries(child, st, "", current)
	_ = child.Close()
	if err != nil {
		return removed, err
	}

	return removed, ignoreGone(unix.Unlinkat(fd, name, unix.AT_REMOVEDIR))
}

// removeDirEntries empties the directory child but its entry skip, if
// any. Child must be the directory stat described; it is made writable
// first, since a read-only tree, such as a Go module cache, cannot be
// emptied otherwise.
func removeDirEntries(child *os.File, st unix.Stat_t, skip string, current func() bool) (int64, error) {
	var now unix.Stat_t
	if err := unix.Fstat(int(child.Fd()), &now); err != nil {
		return 0, err
	}
	if now.Dev != st.Dev || now.Ino != st.Ino {
		return 0, errScratchChanged
	}
	if now.Mode&0o700 != 0o700 {
		if err := child.Chmod(fs.FileMode(now.Mode&0o777) | 0o700); err != nil {
			return 0, err
		}
	}
	runtime.KeepAlive(child)
	names, err := child.Readdirnames(-1)
	if err != nil {
		return 0, err
	}
	var removed int64
	for _, name := range names {
		if name == skip {
			continue
		}
		n, err := removeScratchEntry(child, name, current)
		removed += n
		if err != nil {
			return removed, err
		}
	}

	return removed, nil
}

// ignoreGone treats an entry that is already gone as removed.
func ignoreGone(err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}

	return err
}
