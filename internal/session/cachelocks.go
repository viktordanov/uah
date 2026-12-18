package session

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// Previews and deletions both take exclusive family locks. Serialize
// them before discovery so another pass can't mistake verification of
// an old cache for session activity and select a newer cache instead.
// Locking the open read-only directory creates no file.
func lockCachePrune(sessions *os.File) error {
	err := unix.Flock(int(sessions.Fd()), unix.LOCK_EX|unix.LOCK_NB)
	if errors.Is(err, unix.EWOULDBLOCK) {
		return errors.New("another cache deletion or preview is in progress, retry when it finishes")
	}

	return err
}

// A concurrent fork can hold a duplicate until exec, so closing our
// descriptor alone may leave the next prune seeing a stale lock.
func closeCacheLock(f *os.File) {
	_ = unix.Flock(int(f.Fd()), unix.LOCK_UN)
	_ = f.Close()
}

// Cache ownership must be unique across the store. A child can outlive
// the turn that started it, so lock a whole related family together.
type cacheIndex struct {
	sidecars map[string]cacheSidecar
	orphans  []string
	children map[string][]string
	records  map[string]cacheRecordStamp
	entries  map[string][]cacheDirectory
	ids      map[string]int
	dirs     map[diskIdentity]int
	stamp    cacheRecordStamp
}

func indexCaches(ctx context.Context, sessions *os.File) (cacheIndex, error) {
	return cacheIndex{}.refresh(ctx, sessions)
}

// A write to another session can require a new directory scan. Reuse
// unchanged sidecar projections, including those with very large queues.
func (old cacheIndex) refresh(ctx context.Context, sessions *os.File) (cacheIndex, error) {
	idx := cacheIndex{
		sidecars: make(map[string]cacheSidecar), children: make(map[string][]string),
		records: make(map[string]cacheRecordStamp), entries: make(map[string][]cacheDirectory),
		ids: make(map[string]int), dirs: make(map[diskIdentity]int),
	}
	stamp, err := fileStamp(sessions)
	if err != nil {
		return idx, err
	}
	idx.stamp = stamp
	buf := make([]byte, 32<<10)
	names, err := sessions.Readdirnames(-1)
	if err != nil {
		return idx, err
	}
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return idx, err
		}
		if id, ok := strings.CutSuffix(name, sidecarSuffix); ok && diskSessionID(id) {
			sc, known := old.sidecars[id]
			if !known || !old.sidecarCurrent(sessions, id) {
				sc, err = readCacheSidecar(ctx, sessions, name, buf)
				if err != nil {
					return idx, fmt.Errorf("cannot verify session family from %s (check the sidecar and retry): %w", name, err)
				}
			}
			idx.sidecars[id] = sc
			if sc.parent != "" {
				idx.children[sc.parent] = append(idx.children[sc.parent], id)
			}
		}
		id, ok := strings.CutSuffix(name, cacheRecordSuffix)
		if !ok || !diskSessionID(id) {
			continue
		}
		stamp, err := recordStamp(sessions, name)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return idx, fmt.Errorf("stat %s: %w", name, err)
		}
		idx.records[name] = stamp
		entries, err := old.registrationEntries(sessions, id, name, stamp)
		if err != nil {
			// Even an owner with no operations directory can claim a
			// different cache's UUID or inode. No deletion is safe.
			return idx, fmt.Errorf("cannot verify unique ownership from %s: %w", name, err)
		}
		idx.entries[id] = entries
		for _, entry := range entries {
			idx.ids[entry.ID]++
			idx.dirs[diskIdentity{entry.Device, entry.Inode}]++
		}
	}

	idx.orphans = idx.orphaned(names)

	return idx, nil
}

func (idx cacheIndex) family(id string) []string {
	queue := []string{id}
	seen := map[string]bool{id: true}
	for i := 0; i < len(queue); i++ {
		current := queue[i]
		for _, next := range append(slices.Clip(idx.children[current]), idx.sidecars[current].parent) {
			if diskSessionID(next) && !seen[next] {
				seen[next] = true
				queue = append(queue, next)
			}
		}
	}
	slices.Sort(queue)

	return queue
}

// Lease and runner locks must already exist for the owner. Never create
// a lock to preview a prune, or to bless a directory copied from elsewhere.
type cacheLocks struct {
	// ownerOptional lets the owner lack its lease or runner lock, as a
	// session last opened before leases existed does. A missing one must
	// stay missing (guards), as for a child.
	ownerOptional bool
	mayWatch      bool
	watch         cacheWatch
	checked       cacheIndex
	files         []*os.File
	guards        map[string]cacheRecordStamp // zero means the name must remain absent
	last          time.Time
	lease         time.Time
}

func (l *cacheLocks) close() {
	l.stopWatching()
	for _, f := range l.files {
		closeCacheLock(f)
	}
}

func cacheLockSuffixes() [2]string {
	return [2]string{cacheLeaseSuffix, ".lock"}
}

// Pruning and whole-session removal share the same nonblocking lock.
// Never create a lease for an old session or follow a replaced link.
func lockCacheFile(sessions *os.File, name string) (*os.File, error) {
	file, err := openDiskChild(sessions, name, false)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		_ = file.Close()
		return nil, err
	}

	return file, nil
}

func (l *cacheLocks) take(sessions *os.File, id, owner string) error {
	for _, suffix := range cacheLockSuffixes() {
		name := id + suffix
		file, err := lockCacheFile(sessions, name)
		if (id != owner || l.ownerOptional) && errors.Is(err, fs.ErrNotExist) {
			l.guards[name] = cacheRecordStamp{}
			continue // an older child or one that never started a run
		}
		if err != nil {
			return err
		}
		l.files = append(l.files, file)
		stamp, err := fileStamp(file)
		if err != nil {
			return err
		}
		l.guards[name] = stamp
		info, err := file.Stat()
		if err != nil || !privateCacheFile(info) || info.Size() != 0 {
			return fs.ErrInvalid
		}
		if id == owner && suffix == cacheLeaseSuffix {
			l.lease = info.ModTime()
		}
		if id == owner && info.ModTime().After(l.last) {
			l.last = info.ModTime()
		}
	}

	return nil
}

// An unrelated sidecar can join the family in place, without touching
// the sessions directory. On any change, rebuild from the most recent
// checked graph. Retain newly discovered names for the next unlink.
// Recheck the stamps after a potentially expensive sidecar decode.
func (idx cacheIndex) familyCurrent(ctx context.Context, sessions *os.File, id string, locks *cacheLocks, stamp cacheRecordStamp) bool {
	last := locks.checked
	if stamp == last.stamp && last.sidecarsCurrent(ctx, sessions) {
		return true
	}
	if ctx.Err() != nil {
		return false
	}
	fresh, err := last.refresh(ctx, sessions)
	if err != nil || !maps.Equal(fresh.records, idx.records) ||
		!slices.Equal(fresh.family(id), idx.family(id)) || !slices.Equal(fresh.orphans, idx.orphans) ||
		!fresh.sidecarsCurrent(ctx, sessions) {
		return false
	}
	locks.checked = fresh

	return true
}

// Both preview and deletion authorize a candidate once. Actual removal
// repeats these metadata checks after hashing each file. The open sessions
// handle lets every check resolve just one name without following links.
func (idx cacheIndex) locksCurrent(ctx context.Context, sessions *os.File, id string, locks *cacheLocks) bool {
	current, err := fileStamp(sessions)
	if err != nil || current.file != idx.stamp.file {
		return false
	}
	if ctx.Err() != nil || !idx.metadataCurrent(ctx, sessions, id, locks, current) {
		return false
	}
	for name, before := range locks.guards {
		if ctx.Err() != nil {
			return false
		}
		now, err := recordStamp(sessions, name)
		if before == (cacheRecordStamp{}) && errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil || now != before {
			return false
		}
	}
	after, err := fileStamp(sessions)
	if locks.watch != nil && !locks.watch.unchanged() {
		locks.stopWatching()

		return false
	}

	return err == nil && after == current && ctx.Err() == nil
}

func (idx cacheIndex) lockFamily(sessions *os.File, id string) (cacheLocks, string) {
	return idx.lockFamilyWith(sessions, id, false)
}

// lockFamilyWith is lockFamily; ownerOptional accepts an owner without a
// lease or runner lock (cacheLocks.ownerOptional).
func (idx cacheIndex) lockFamilyWith(sessions *os.File, id string, ownerOptional bool) (cacheLocks, string) {
	locks := cacheLocks{ownerOptional: ownerOptional}
	if _, ok := idx.sidecars[id]; !ok {
		return locks, "missing session metadata"
	}
	if _, orphan := slices.BinarySearch(idx.orphans, id); orphan {
		return locks, "unverified parent, check the session sidecar"
	}
	locks.checked = idx
	locks.guards = make(map[string]cacheRecordStamp)
	for _, sid := range append(idx.family(id), idx.orphans...) {
		if err := locks.take(sessions, sid, id); err != nil {
			if errors.Is(err, unix.EWOULDBLOCK) {
				if _, orphan := slices.BinarySearch(idx.orphans, sid); orphan {
					return locks, "busy child with unverified ancestry: " + sid
				}
				return locks, "open session, busy child or background job"
			}

			return locks, "missing or unsafe session lock for " + sid
		}
		if !idx.sidecarCurrent(sessions, sid) {
			return locks, "missing or changed session metadata"
		}
		sc := idx.sidecars[sid]
		locks.guards[sid+sidecarSuffix] = sc.stamp
		if sid == id && sc.last.After(locks.last) {
			locks.last = sc.last
		}
	}
	// A runner can append a transcript before it updates the sidecar.
	file, err := openDiskChild(sessions, id+sessionFileSuffix, false)
	if err != nil {
		return locks, "missing or unsafe session history"
	}
	defer file.Close()
	stamp, err := fileStamp(file)
	if err != nil {
		return locks, "session activity could not be checked"
	}
	locks.guards[id+sessionFileSuffix] = stamp
	if modified := stamp.modTime(); modified.After(locks.last) {
		locks.last = modified
	}

	return locks, ""
}

func (idx cacheIndex) owner(sessions, dir *os.File, id, scratch string) (cacheDirectory, bool) {
	info, err := dir.Stat()
	if err != nil || !privateCacheFile(info) {
		return cacheDirectory{}, false
	}
	owner, marked, err := idx.registered(sessions, dir, id, scratch, diskID(info))

	return owner, err == nil && marked
}

// Matching registration allows read-only accounting. Deletion also requires
// a private root, checked again by owner on each pass through the path.
func (idx cacheIndex) registered(sessions, dir *os.File, id, scratch string, identity diskIdentity) (cacheDirectory, bool, error) {
	record, err := readCacheRecord(sessions, id)
	if absentCachePath(err) || errors.Is(err, fs.ErrInvalid) {
		return cacheDirectory{}, false, nil
	}
	if err != nil {
		return cacheDirectory{}, false, err
	}
	entry, ok := record.directory(scratch, identity)
	if !ok || idx.dirs[identity] != 1 || idx.ids[entry.ID] != 1 {
		return cacheDirectory{}, false, nil
	}
	marked, err := entry.marked(dir)

	return entry, marked, err
}
