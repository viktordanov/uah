package session

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"slices"
	"strings"
	"syscall"
	"time"
)

const (
	cacheRecordSuffix = ".caches.json"
	cacheRoot         = "uah-cache"
	goCacheName       = "go-build"
	cacheIDFile       = ".uah-cache-id"
)

// An exact directory name in temporary storage alone never proves
// ownership. The record in sessions/ must agree with the directory's
// identity and its private marker.
type cacheRecord struct {
	Version   int              `json:"version"`
	SessionID string           `json:"session_id"`
	Caches    []cacheDirectory `json:"caches"`
}

type cacheDirectory struct {
	Scratch string `json:"scratch"`
	ID      string `json:"id"`
	Device  int64  `json:"device"`
	Inode   uint64 `json:"inode"`
}

func (r *SessionDisk) noteModified(mtime time.Time) {
	if mtime.After(r.modified) {
		r.modified = mtime
	}
}

func (d *diskScan) operations(ctx context.Context, sessions *os.File, op diskFile) error {
	if !op.IsDir() || !diskSessionID(op.Name()) {
		return d.other(ctx, op)
	}
	row := d.row(op.Name(), op.ModTime())
	return d.children(ctx, op.dir, op.Name(), func(e diskFile) error {
		if e.IsDir() && slices.Contains(ScratchDirNames(), e.Name()) {
			return d.scratch(ctx, sessions, row, e)
		}
		n, mtime, err := d.measure(ctx, e)
		row.Bytes.Tools += n
		row.noteModified(mtime)

		return err
	})
}

func (d *diskScan) scratch(ctx context.Context, sessions *os.File, row *SessionDisk, scratch diskFile) error {
	// Removal of the last file can leave the directory itself as the
	// only record of activity, including in an empty cache root.
	row.noteModified(scratch.ModTime())
	return d.children(ctx, scratch.dir, scratch.Name(), func(e diskFile) error {
		if e.IsDir() && e.Name() == cacheRoot {
			row.noteModified(e.ModTime())
			return d.children(ctx, e.dir, e.Name(), func(cache diskFile) error {
				if cache.IsDir() && cache.Name() == goCacheName {
					return d.goCache(ctx, sessions, row, scratch.Name(), cache)
				}

				return d.scratchSize(ctx, row, cache, &row.Bytes.Scratch)
			})
		}
		bucket := &row.Bytes.Scratch
		if e.IsDir() && e.Name() == goCacheName {
			bucket = &row.Bytes.Legacy
		}

		return d.scratchSize(ctx, row, e, bucket)
	})
}

func (d *diskScan) scratchSize(ctx context.Context, row *SessionDisk, e diskFile, bucket *int64) error {
	n, mtime, err := d.measure(ctx, e)
	*bucket += n
	row.noteModified(mtime)

	return err
}

// Use the same handle for the ownership check and the byte count.
// A replacement at the same path cannot inherit the original's status.
func (d *diskScan) goCache(ctx context.Context, sessions *os.File, row *SessionDisk, scratch string, cache diskFile) error {
	dir, err := openDiskChild(cache.dir, cache.Name(), true)
	if err != nil {
		return d.openError(err)
	}
	defer dir.Close()
	info, err := dir.Stat()
	if err != nil {
		return err
	}
	n, mtime, err := d.measureDir(ctx, dir, info.ModTime())
	if err != nil {
		return err
	}
	row.noteModified(mtime)
	if ownedCache(sessions, row.ID, scratch, dir, diskID(info)) {
		row.Bytes.Managed += n
	} else {
		row.Bytes.Scratch += n
	}

	return nil
}

func ownedCache(sessions *os.File, id, scratch string, dir *os.File, identity diskIdentity) bool {
	record, err := readCacheRecord(sessions, id)

	return err == nil && record.matches(dir, scratch, identity)
}

func (r cacheRecord) matches(dir *os.File, scratch string, identity diskIdentity) bool {
	entry, ok := r.directory(scratch, identity)
	if !ok {
		return false
	}
	marked, err := entry.marked(dir)

	return err == nil && marked
}

// Always match the registration before opening the marker. In particular,
// a replacement directory's unreadable files say nothing about this cache.
func (r cacheRecord) directory(scratch string, identity diskIdentity) (cacheDirectory, bool) {
	for _, entry := range r.Caches {
		if entry.Scratch == scratch && entry.Device == identity.device && entry.Inode == identity.inode {
			return entry, true
		}
	}

	return cacheDirectory{}, false
}

// Missing or unsafe markers are not evidence of ownership. A read failure
// is different: the directory may still hold registered payloads.
func (entry cacheDirectory) marked(dir *os.File) (bool, error) {
	marker, err := openDiskChild(dir, cacheIDFile, false)
	if absentCachePath(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer marker.Close()
	info, err := marker.Stat()
	if err != nil {
		return false, err
	}
	if !privateCacheFile(info) || diskID(info).device != entry.Device {
		return false, nil
	}
	b, err := io.ReadAll(io.LimitReader(marker, 38))
	if err != nil {
		return false, err
	}

	// readCacheRecord validates the canonical, unique UUID.
	return strings.TrimSuffix(string(b), "\n") == entry.ID, nil
}

func absentCachePath(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) ||
		errors.Is(err, syscall.ELOOP) || errors.Is(err, errDiskReplacement)
}
