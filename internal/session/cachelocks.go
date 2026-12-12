package session

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// Previews and deletions both take exclusive family locks. Serialize
// them before discovery so another pass can't mistake verification of
// an old cache for session activity and select a newer cache instead.
// Locking the open read-only directory creates no file. Close releases it.
func lockCachePrune(sessions *os.File) error {
	err := unix.Flock(int(sessions.Fd()), unix.LOCK_EX|unix.LOCK_NB)
	if errors.Is(err, unix.EWOULDBLOCK) {
		return errors.New("another cache deletion or preview is in progress, retry when it finishes")
	}

	return err
}

// Cache ownership must be unique across the store. A child can outlive
// the turn that started it, so lock a whole related family together.
type cacheIndex struct {
	sidecars map[string]cacheRecordStamp
	parents  map[string]string
	children map[string][]string
	records  map[string]cacheRecordStamp
	entries  map[string][]cacheDirectory
	ids      map[string]int
	dirs     map[diskIdentity]int
	root     diskIdentity
	stamp    time.Time
}

func indexCaches(ctx context.Context, sessions *os.File) (cacheIndex, error) {
	idx := cacheIndex{
		sidecars: make(map[string]cacheRecordStamp),
		parents:  make(map[string]string), children: make(map[string][]string),
		records: make(map[string]cacheRecordStamp), entries: make(map[string][]cacheDirectory),
		ids: make(map[string]int), dirs: make(map[diskIdentity]int),
	}
	info, err := sessions.Stat()
	if err != nil {
		return idx, err
	}
	idx.root, idx.stamp = diskID(info), info.ModTime()
	names, err := sessions.Readdirnames(-1)
	if err != nil {
		return idx, err
	}
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return idx, err
		}
		if id, ok := strings.CutSuffix(name, sidecarSuffix); ok && diskSessionID(id) {
			stamp, err := recordStamp(sessions, name)
			if err != nil {
				continue
			}
			idx.sidecars[id] = stamp
			var sc Sidecar
			if readDiskJSON(sessions, name, &sc) {
				idx.parents[id] = sc.Parent
				if diskSessionID(sc.Parent) {
					idx.children[sc.Parent] = append(idx.children[sc.Parent], id)
				}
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
		record, err := readCacheRecord(sessions, id)
		if absentCachePath(err) || errors.Is(err, fs.ErrInvalid) {
			continue
		}
		if err != nil {
			// Even an owner with no operations directory can claim a
			// different cache's UUID or inode. No deletion is safe.
			return idx, fmt.Errorf("cannot verify unique ownership from %s: %w", name, err)
		}
		idx.entries[id] = record.Caches
		for _, entry := range record.Caches {
			idx.ids[entry.ID]++
			idx.dirs[diskIdentity{entry.Device, entry.Inode}]++
		}
	}

	return idx, nil
}

func (idx cacheIndex) family(id string) []string {
	queue := []string{id}
	seen := map[string]bool{id: true}
	for i := 0; i < len(queue); i++ {
		current := queue[i]
		for _, next := range append(slices.Clip(idx.children[current]), idx.parents[current]) {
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
	checked time.Time
	files   []*os.File
	owner   []*os.File // fixed subset for checking each unlink
	last    time.Time
	lease   time.Time
}

func (l *cacheLocks) close() {
	for _, f := range l.files {
		_ = f.Close()
	}
}

func cacheLockSuffixes() [2]string {
	return [2]string{cacheLeaseSuffix, ".lock"}
}

func (l *cacheLocks) take(sessions *os.File, id, owner string) error {
	for _, suffix := range cacheLockSuffixes() {
		name := id + suffix
		file, err := openDiskChild(sessions, name, false)
		if id != owner && errors.Is(err, fs.ErrNotExist) {
			continue // an older child or one that never started a run
		}
		if err != nil {
			return err
		}
		l.files = append(l.files, file)
		if id == owner {
			l.owner = append(l.owner, file)
		}
		if err := unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
			return err
		}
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

// A sidecar replacement changes the store timestamp even if it belongs
// to an unrelated session. Rebuild the index only on change. Reuse the
// checked timestamp for the remaining files under this family's locks.
func (idx cacheIndex) locksCurrent(ctx context.Context, sessions *os.File, id string, locks *cacheLocks) bool {
	info, err := sessions.Stat()
	if err != nil || diskID(info) != idx.root {
		return false
	}
	files := locks.owner
	if locks.checked.IsZero() {
		files = locks.files
		locks.checked = idx.stamp
	}
	if !info.ModTime().Equal(locks.checked) {
		if !idx.familyCurrent(ctx, sessions, id, locks) {
			return false
		}
		now, err := sessions.Stat()
		if err != nil || !now.ModTime().Equal(info.ModTime()) {
			return false
		}
		files = locks.files
	}
	locks.checked = info.ModTime()
	for _, held := range files {
		current, err := openDiskChild(sessions, filepath.Base(held.Name()), false)
		if err != nil {
			return false
		}
		now, statErr := current.Stat()
		_ = current.Close()
		original, err := held.Stat()
		if statErr != nil || err != nil || !privateCacheFile(now) || !os.SameFile(original, now) {
			return false
		}
	}

	return true
}

// sessions is a fresh handle opened by stillOwned. Any change to a
// registration, relative, or previously missing family lock invalidates
// the deletion, even when the candidate's own paths are unchanged.
func (idx cacheIndex) familyCurrent(ctx context.Context, sessions *os.File, id string, locks *cacheLocks) bool {
	current, err := indexCaches(ctx, sessions)
	if err != nil || current.root != idx.root || !maps.Equal(current.records, idx.records) {
		return false
	}
	family := idx.family(id)
	if !slices.Equal(family, current.family(id)) {
		return false
	}
	held := make(map[string]bool, len(locks.files))
	for _, file := range locks.files {
		held[filepath.Base(file.Name())] = true
	}
	for _, sid := range family {
		parent, ok := current.parents[sid]
		if !ok || parent != idx.parents[sid] || current.sidecars[sid] != idx.sidecars[sid] {
			return false
		}
		for _, suffix := range cacheLockSuffixes() {
			name := sid + suffix
			if !held[name] {
				if _, err := recordStamp(sessions, name); !errors.Is(err, fs.ErrNotExist) {
					return false
				}
			}
		}
	}

	return true
}

func (idx cacheIndex) lockFamily(sessions *os.File, id string) (cacheLocks, string) {
	var locks cacheLocks
	for _, sid := range idx.family(id) {
		if err := locks.take(sessions, sid, id); err != nil {
			if errors.Is(err, unix.EWOULDBLOCK) {
				return locks, "open session, busy child or background job"
			}

			return locks, "missing or unsafe session lock"
		}
		parent, known := idx.parents[sid]
		var sc Sidecar
		if !known || !readDiskJSON(sessions, sid+sidecarSuffix, &sc) || sc.Parent != parent {
			return locks, "missing or changed session metadata"
		}
		if sid == id {
			for _, stamp := range []time.Time{sc.Created, sc.LastActivity} {
				if stamp.After(locks.last) {
					locks.last = stamp
				}
			}
		}
	}
	// A runner can append a transcript before it updates the sidecar.
	file, err := openDiskChild(sessions, id+sessionFileSuffix, false)
	if err != nil {
		return locks, "missing or unsafe session history"
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return locks, "session activity could not be checked"
	}
	if info.ModTime().After(locks.last) {
		locks.last = info.ModTime()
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
