package session

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"strings"
)

// A sidecar update can trigger another directory scan. Reuse an
// unchanged registration, including a previously invalid one.
func (idx cacheIndex) registrationEntries(sessions *os.File, id, name string, stamp diskStamp) ([]cacheDirectory, error) {
	if idx.records[name] == stamp {
		return idx.entries[id], nil
	}
	record, err := readCacheRecord(sessions, id)
	if absentCachePath(err) || errors.Is(err, fs.ErrInvalid) {
		return nil, nil
	}

	return record.Caches, err
}

// Include invalid records. An in-place edit can turn any one of them
// into a competing claim without touching the sessions directory.
func (idx cacheIndex) recordsCurrent(ctx context.Context, sessions *os.File) bool {
	for name, before := range idx.records {
		if ctx.Err() != nil {
			return false
		}
		now, err := childStamp(sessions, name)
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
	if err != nil || diskID(info) != idx.stamp.file {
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
