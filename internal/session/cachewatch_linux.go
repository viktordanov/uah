package session

import (
	"os"
	"runtime"
	"strconv"

	"golang.org/x/sys/unix"
)

type cacheInotify struct{ fd int }

func newCacheWatch(sessions *os.File, count int) cacheWatch {
	var fs unix.Statfs_t
	err := unix.Fstatfs(int(sessions.Fd()), &fs)
	runtime.KeepAlive(sessions)
	if err != nil || count > 16384 {
		return nil
	}
	// Remote writers on network filesystems need not emit local events.
	switch uint32(fs.Type) {
	case unix.EXT4_SUPER_MAGIC, unix.XFS_SUPER_MAGIC, unix.BTRFS_SUPER_MAGIC,
		unix.TMPFS_MAGIC, unix.F2FS_SUPER_MAGIC, unix.OVERLAYFS_SUPER_MAGIC:
	default:
		return nil
	}
	fd, err := unix.InotifyInit1(unix.IN_CLOEXEC | unix.IN_NONBLOCK)
	if err != nil {
		return nil
	}

	return &cacheInotify{fd: fd}
}

func (w *cacheInotify) add(file *os.File) bool {
	// Subscribe to the verified inode, even if its name changes. inotify
	// keeps the mark after close. Missing procfs means exact checks.
	path := "/proc/self/fd/" + strconv.Itoa(int(file.Fd()))
	mask := unix.IN_MODIFY | unix.IN_ATTRIB | unix.IN_CLOSE_WRITE | unix.IN_DELETE_SELF | unix.IN_MOVE_SELF
	_, err := unix.InotifyAddWatch(w.fd, path, uint32(mask))
	runtime.KeepAlive(file)
	if err != nil {
		return false
	}
	_ = file.Close()

	return true
}

func (w *cacheInotify) unchanged() bool {
	// Any readable event (including IN_IGNORED and IN_Q_OVERFLOW) or
	// poll error invalidates the entire snapshot.
	n, err := unix.Poll([]unix.PollFd{{Fd: int32(w.fd), Events: unix.POLLIN}}, 0)

	return err == nil && n == 0
}

func (w *cacheInotify) close() {
	_ = unix.Close(w.fd)
}
