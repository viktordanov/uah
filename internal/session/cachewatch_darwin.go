package session

import (
	"os"
	"runtime"

	"golang.org/x/sys/unix"
)

type cacheVnodes struct {
	queue int
	files []*os.File
}

func newCacheWatch(sessions *os.File, count int) cacheWatch {
	// Leave room for opening the cache path, reading a payload and
	// handling other process activity. kqueue holds one fd per vnode.
	var limit unix.Rlimit
	if count > 4096 || unix.Getrlimit(unix.RLIMIT_NOFILE, &limit) != nil || uint64(count+64) > limit.Cur {
		return nil
	}
	var fs unix.Statfs_t
	err := unix.Fstatfs(int(sessions.Fd()), &fs)
	runtime.KeepAlive(sessions)
	if err != nil || fs.Flags&unix.MNT_LOCAL == 0 || unix.ByteSliceToString(fs.Fstypename[:]) != "apfs" {
		return nil
	}
	q, err := unix.Kqueue()
	if err != nil {
		return nil
	}
	unix.CloseOnExec(q)

	return &cacheVnodes{queue: q}
}

func (w *cacheVnodes) add(file *os.File) bool {
	var event unix.Kevent_t
	unix.SetKevent(&event, int(file.Fd()), unix.EVFILT_VNODE, unix.EV_ADD|unix.EV_CLEAR)
	event.Fflags = unix.NOTE_WRITE | unix.NOTE_EXTEND | unix.NOTE_ATTRIB |
		unix.NOTE_LINK | unix.NOTE_RENAME | unix.NOTE_DELETE | unix.NOTE_REVOKE
	if _, err := unix.Kevent(w.queue, []unix.Kevent_t{event}, nil, &unix.Timespec{}); err != nil {
		return false
	}
	w.files = append(w.files, file)

	return true
}

func (w *cacheVnodes) unchanged() bool {
	var event [1]unix.Kevent_t
	n, err := unix.Kevent(w.queue, nil, event[:], &unix.Timespec{})

	return err == nil && n == 0
}

func (w *cacheVnodes) close() {
	_ = unix.Close(w.queue)
	for _, f := range w.files {
		_ = f.Close()
	}
}
