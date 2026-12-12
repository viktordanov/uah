package session

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
)

// Metadata and permissions were observed during enumeration. A hit can
// change an executable's directory without changing the program at all.
// Preserve directory identity and timestamps through the final unlink.
func (t *cacheTree) subdir(ctx context.Context, parent *os.File, info fs.FileInfo, bucket, executableKey string) error {
	name := info.Name()
	switch {
	case bucket == "" && lowerHex(name, 2):
		bucket = name
	case executableKey == "" && bucket != "" && goEntry(bucket, name) && strings.HasSuffix(name, "-d"):
		executableKey = name
	default:
		t.reason = unsafeCache
		return nil
	}
	dir, err := openDiskChild(parent, name, true)
	if err != nil {
		return err
	}
	defer dir.Close()
	stamp, err := fileStamp(dir)
	if err != nil || stamp.file != diskID(info) || !stamp.modTime().Equal(info.ModTime()) {
		return errDiskReplacement
	}
	fmt.Fprintln(t.sum, stamp.changed)
	before, start := t.files, len(t.targets)
	if err := t.visit(ctx, dir, bucket, executableKey); err != nil {
		return err
	}
	if now, err := recordStamp(parent, name); err != nil || now != stamp {
		return errCachePayloadChanged
	}
	// Unlinking the program also touches its directory, so an empty
	// directory cannot prove recent use on a later pass.
	if executableKey != "" && t.files > before && info.ModTime().After(t.newest) {
		t.newest = info.ModTime()
	}
	for i := start; i < len(t.targets); i++ {
		if executableKey == "" {
			t.targets[i].bucketStamp = &stamp
		} else {
			t.targets[i].executableStamp = &stamp
		}
	}

	return nil
}

// Check pins explicitly, even on filesystems with coarse timestamps.
func (stamp cacheRecordStamp) intact(dir *os.File) bool {
	if current, err := fileStamp(dir); err != nil || current != stamp {
		return false
	}
	_, err := recordStamp(dir, cachePin)

	return errors.Is(err, fs.ErrNotExist)
}

func (stamp cacheRecordStamp) open(parent *os.File, name string) (*os.File, error) {
	dir, err := openPrivateCacheDir(parent, name)
	if err != nil {
		return nil, err
	}
	if !stamp.intact(dir) {
		_ = dir.Close()

		return nil, errCachePayloadChanged
	}

	return dir, nil
}

// Reopen after hashing, since even a bucket can have been renamed.
func (p cachePayload) parent(root *os.File) (*os.File, error) {
	bucket, err := p.bucketStamp.open(root, p.bucket)
	if err != nil || p.executable == "" {
		return bucket, err
	}
	defer bucket.Close()

	return p.executableStamp.open(bucket, p.key)
}

// Check each distinct path before previewing or deleting the first
// payload. The sorted walk keeps all targets in a bucket together.
func (t *cacheTree) pathsCurrent(ctx context.Context, root *os.File) bool {
	var bucket *cacheRecordStamp
	for _, p := range t.targets {
		if bucket == p.bucketStamp && p.executable == "" {
			continue
		}
		if ctx.Err() != nil {
			return false
		}
		dir, err := p.parent(root)
		if err != nil {
			return false
		}
		_ = dir.Close()
		bucket = p.bucketStamp
	}

	return t.intact(root)
}

func (t *cacheTree) intact(root *os.File) bool {
	return t.rootStamp.intact(root)
}
