package session

import (
	"context"
	"os"
	"runtime"
	"strings"

	"golang.org/x/sys/unix"
)

// An in-place rewrite need not change the directory timestamp, the
// record's length or its mtime. The OS updates ctime even on chtimes.
type cacheRecordStamp struct {
	file    diskIdentity
	changed unix.Timespec
	size    int64
}

func recordStamp(sessions *os.File, name string) (cacheRecordStamp, error) {
	var st unix.Stat_t
	err := unix.Fstatat(int(sessions.Fd()), name, &st, unix.AT_SYMLINK_NOFOLLOW)
	runtime.KeepAlive(sessions)

	return cacheRecordStamp{diskIdentity{int64(st.Dev), st.Ino}, st.Ctim, st.Size}, err
}

// Check every original record once per candidate after hashing the
// entire tree. Include invalid records that could become competing claims.
func (idx cacheIndex) recordsCurrent(ctx context.Context, sessions *os.File) bool {
	for name, before := range idx.records {
		if ctx.Err() != nil {
			return false
		}
		now, err := recordStamp(sessions, name)
		if err != nil || now != before {
			return false
		}
	}

	return true
}

// A registration can be durable before its directory is published.
// Look again for any registered outputs missing from discovery.
func (idx cacheIndex) inventoryCurrent(ctx context.Context, sessions *os.File, caches []CacheItem) bool {
	current, err := openCacheSessions(sessions.Name())
	if err != nil {
		return false
	}
	defer current.Close()
	info, err := current.Stat()
	if err != nil || diskID(info) != idx.root {
		return false
	}
	seen := make(map[cacheDirectory]bool, len(caches))
	for i := range caches {
		if caches[i].Kind == managedCache {
			seen[caches[i].owner] = true
		}
	}
	for id, entries := range idx.entries {
		for _, entry := range entries {
			if ctx.Err() != nil || !seen[entry] && idx.published(current, id, entry) {
				return false
			}
		}
	}
	names, err := current.Readdirnames(-1)
	if err != nil {
		return false
	}
	for _, name := range names {
		if id, ok := strings.CutSuffix(name, cacheRecordSuffix); ok && diskSessionID(id) {
			if _, known := idx.records[name]; !known {
				return false
			}
		}
	}

	return idx.recordsCurrent(ctx, current)
}

// An unreadable path could hide an output just as a new directory can.
func (idx cacheIndex) published(sessions *os.File, id string, entry cacheDirectory) bool {
	dir, err := openMeasuredCache(sessions, id, entry.Scratch)
	if err != nil {
		return !absentCachePath(err)
	}
	defer dir.Close()
	info, err := dir.Stat()
	if err != nil {
		return true
	}
	_, marked, err := idx.registered(sessions, dir, id, entry.Scratch, diskID(info))

	return err != nil || marked
}
