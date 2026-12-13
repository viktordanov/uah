package session

import (
	"context"
	"os"
)

// A watch is a one-way invalidation signal for a single verified snapshot.
// add takes ownership of the file on success. Never reuse a watch after an
// event, overflow or error. Unavailable watches leave exact checks in place.
type cacheWatch interface {
	add(*os.File) bool
	unchanged() bool
	close()
}

func (l *cacheLocks) stopWatching() {
	if l.watch != nil {
		l.watch.close()
		l.watch = nil
	}
}

// Watch the original inodes before validating every name again. A rename
// during setup also changes the enclosing directory's stamp. Invalid
// registrations count too, since an in-place edit can turn one into a claim.
func (idx cacheIndex) startWatch(ctx context.Context, sessions *os.File) cacheWatch {
	w := newCacheWatch(sessions, len(idx.sidecars)+len(idx.records))
	if w == nil {
		return nil
	}
	add := func(name string, before cacheRecordStamp) bool {
		if ctx.Err() != nil {
			return false
		}
		file, err := openDiskChild(sessions, name, false)
		if err != nil {
			return false
		}
		stamp, err := fileStamp(file)
		if err != nil || stamp != before || !w.add(file) {
			_ = file.Close()

			return false
		}

		return true
	}
	for _, sc := range idx.sidecars {
		if !add(sc.name, sc.stamp) {
			w.close()

			return nil
		}
	}
	for name, stamp := range idx.records {
		if !add(name, stamp) {
			w.close()

			return nil
		}
	}

	return w
}

// The sessions directory, family guards and selected owner are always
// checked directly. Only the two store-wide sweeps can reuse a quiet watch.
func (idx cacheIndex) metadataCurrent(ctx context.Context, sessions *os.File, id string, l *cacheLocks, stamp cacheRecordStamp) bool {
	stable := stamp == l.checked.stamp
	if l.watch != nil {
		if stable && l.watch.unchanged() {
			return true
		}
		l.stopWatching()
	} else if l.mayWatch && stable {
		l.watch = l.checked.startWatch(ctx, sessions)
		if l.watch == nil {
			// Don't retry an unsupported filesystem or an exhausted
			// descriptor budget for every remaining payload.
			l.mayWatch = false
		}
	}

	return idx.familyCurrent(ctx, sessions, id, l, stamp) && idx.recordsCurrent(ctx, sessions)
}
