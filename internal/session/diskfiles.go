package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// diskFile is a regular file or directory reported by Readdir. All opens
// use its directory handle and one name, never a path from file contents.
type diskFile struct {
	fs.FileInfo

	dir *os.File
}

var errDiskReplacement = errors.New("file replaced by a link or special file")

// openDiskChild keeps a replaced directory from leading the scan through a
// symlink. Nonblocking opens also keep a FIFO swapped for a file from
// hanging the command.
func openDiskChild(dir *os.File, name string, directory bool) (*os.File, error) {
	if name == "." || !filepath.IsLocal(name) || name != filepath.Base(name) {
		return nil, fs.ErrInvalid
	}
	flags := unix.O_RDONLY | unix.O_NOFOLLOW | unix.O_NONBLOCK | unix.O_CLOEXEC
	if directory {
		flags |= unix.O_DIRECTORY
	}
	fd, err := unix.Openat(int(dir.Fd()), name, flags, 0)
	runtime.KeepAlive(dir)
	if err != nil {
		return nil, &fs.PathError{Op: "open", Path: filepath.Join(dir.Name(), name), Err: err}
	}
	f := os.NewFile(uintptr(fd), filepath.Join(dir.Name(), name))
	if !directory {
		info, err := f.Stat()
		if err != nil {
			_ = f.Close()

			return nil, err
		}
		if !info.Mode().IsRegular() || linked(info) {
			_ = f.Close()

			return nil, errDiskReplacement
		}
	}

	return f, nil
}

func linked(info fs.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)

	return !ok || st.Nlink > 1
}

const diskRecordLimit = 8 << 20

// readDiskJSON is for small metadata files only. A partial write or
// oversized record leaves the bytes counted but attribution unknown.
func readDiskJSON(dir *os.File, name string, dst any) bool {
	f, err := openDiskChild(dir, name, false)
	if err != nil {
		return false
	}
	defer f.Close()
	buf, err := io.ReadAll(io.LimitReader(f, diskRecordLimit+1))

	return err == nil && len(buf) <= diskRecordLimit && json.Unmarshal(buf, dst) == nil
}

type diskIdentity struct {
	device int64
	inode  uint64
}

func diskID(info fs.FileInfo) diskIdentity {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return diskIdentity{}
	}

	return diskIdentity{int64(st.Dev), st.Ino}
}

// Only multiply linked files need an identity table. Count them once
// outside any session, and never read their contents as session metadata.
type diskWalker struct {
	links       map[diskIdentity]bool
	sharedBytes int64
	skipped     int
}

func (w *diskWalker) entries(ctx context.Context, dir *os.File, visit func(diskFile) error) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		entries, err := dir.Readdir(256)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		for _, info := range entries {
			switch {
			case !info.IsDir() && !info.Mode().IsRegular():
				w.skipped++
			case info.Mode().IsRegular() && linked(info):
				if w.links == nil {
					w.links = make(map[diskIdentity]bool)
				}
				id := diskID(info)
				if !w.links[id] {
					w.links[id] = true
					w.sharedBytes += info.Size()
				}
			default:
				if err := visit(diskFile{info, dir}); err != nil {
					return err
				}
			}
		}
	}
}

// Between Readdir and openat, a live session can remove a temporary
// directory or replace it with a link. Other open errors still matter.
func (w *diskWalker) openError(err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if errors.Is(err, unix.ELOOP) || errors.Is(err, unix.ENOTDIR) || errors.Is(err, errDiskReplacement) {
		w.skipped++

		return nil
	}

	return err
}

func (w *diskWalker) children(ctx context.Context, parent *os.File, name string, visit func(diskFile) error) error {
	f, err := openDiskChild(parent, name, true)
	if err != nil {
		return w.openError(err)
	}
	defer f.Close()

	return w.entries(ctx, f, visit)
}

// measure returns the logical file bytes and last modification time of
// an entry, descending into directories without following links.
func (w *diskWalker) measure(ctx context.Context, e diskFile) (int64, time.Time, error) {
	last := e.ModTime()
	if !e.IsDir() {
		return e.Size(), last, nil
	}
	dir, err := openDiskChild(e.dir, e.Name(), true)
	if err != nil {
		return 0, time.Time{}, w.openError(err)
	}
	defer dir.Close()

	return w.measureDir(ctx, dir, last)
}

func (w *diskWalker) measureDir(ctx context.Context, dir *os.File, last time.Time) (int64, time.Time, error) {
	var total int64
	err := w.entries(ctx, dir, func(child diskFile) error {
		n, mtime, err := w.measure(ctx, child)
		total += n
		if mtime.After(last) {
			last = mtime
		}

		return err
	})

	return total, last, err
}

// The helpers below are shared by sandbox caches and the picker cache.
// They name no cache concept: a stamp identifies one version of a file,
// and a private file belongs to this user and allows no group or other
// writes.

// An in-place rewrite need not change the directory timestamp, the
// file's length or its mtime. The OS updates ctime even on chtimes.
type diskStamp struct {
	file              diskIdentity
	changed, modified unix.Timespec
	size, mode, links int64
	uid               uint32
}

func newDiskStamp(st *unix.Stat_t) diskStamp {
	return diskStamp{
		file: diskIdentity{int64(st.Dev), st.Ino}, changed: st.Ctim, modified: st.Mtim,
		size: st.Size, mode: int64(st.Mode), uid: st.Uid, links: int64(st.Nlink),
	}
}

func (s diskStamp) modTime() time.Time {
	return time.Unix(s.modified.Unix())
}

func stampOf(f *os.File) (diskStamp, error) {
	var st unix.Stat_t
	err := unix.Fstat(int(f.Fd()), &st)
	runtime.KeepAlive(f)

	return newDiskStamp(&st), err
}

// childStamp does not follow a link at name.
func childStamp(dir *os.File, name string) (diskStamp, error) {
	var st unix.Stat_t
	err := unix.Fstatat(int(dir.Fd()), name, &st, unix.AT_SYMLINK_NOFOLLOW)
	runtime.KeepAlive(dir)

	return newDiskStamp(&st), err
}

func privateFile(info fs.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)

	return ok && stat.Uid == uint32(os.Geteuid()) && info.Mode().Perm()&0o022 == 0 &&
		(info.IsDir() || info.Mode().IsRegular() && stat.Nlink == 1)
}

func openPrivateDir(parent *os.File, name string) (*os.File, error) {
	dir, err := openDiskChild(parent, name, true)
	if err != nil {
		return nil, err
	}
	if info, err := dir.Stat(); err != nil || !privateFile(info) {
		_ = dir.Close()

		return nil, fs.ErrPermission
	}

	return dir, nil
}

// createPrivateFile creates a new 0600 file and never replaces one.
func createPrivateFile(parent *os.File, name string) (*os.File, error) {
	if name == "." || !filepath.IsLocal(name) || name != filepath.Base(name) {
		return nil, fs.ErrInvalid
	}
	fd, err := unix.Openat(int(parent.Fd()), name, unix.O_CREAT|unix.O_EXCL|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_RDWR, 0o600)
	runtime.KeepAlive(parent)
	if err != nil {
		return nil, fmt.Errorf("create %s: %w", name, err)
	}

	return os.NewFile(uintptr(fd), filepath.Join(parent.Name(), name)), nil
}

// closeLocked releases a flock before closing f. A concurrent fork can
// hold a duplicate descriptor until exec, so closing ours alone could
// leave the next locker seeing a stale lock.
func closeLocked(f *os.File) {
	_ = unix.Flock(int(f.Fd()), unix.LOCK_UN)
	_ = f.Close()
}
