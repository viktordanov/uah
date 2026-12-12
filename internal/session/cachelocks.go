package session

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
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
		parents: make(map[string]string), children: make(map[string][]string),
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
	files []*os.File
	owner []*os.File // fixed subset for checking each unlink
	last  time.Time
	lease time.Time
}

func (l *cacheLocks) close() {
	for _, f := range l.files {
		_ = f.Close()
	}
}

func (l *cacheLocks) take(sessions *os.File, id, owner string) error {
	for _, suffix := range []string{cacheLeaseSuffix, ".lock"} {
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

// Advisory locks protect the opened files. Ensure their names still
// identify those same files in the original, unchanged owner index.
func (idx cacheIndex) locksCurrent(sessions *os.File, files []*os.File) bool {
	info, err := sessions.Stat()
	if err != nil || diskID(info) != idx.root || !info.ModTime().Equal(idx.stamp) {
		return false
	}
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
