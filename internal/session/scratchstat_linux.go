package session

import (
	"os"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// statChanged is the change time (ctime) st holds.
func statChanged(st *syscall.Stat_t) time.Time { return time.Unix(st.Ctim.Unix()) }

// crossesMount reports whether the directory name in dir is the root of
// a mount other than dir's: a bind mount of a directory on the same
// filesystem has its own mount but not its own device. Where statx cannot
// tell (STATX_MNT_ID came with Linux 5.8), it reports a crossing, so the
// scratch is skipped rather than emptied through a mount.
func crossesMount(dir *os.File, name string) bool {
	here, ok := mountID(dir, ".")
	if !ok {
		return true
	}
	there, ok := mountID(dir, name)

	return !ok || there != here
}

func mountID(dir *os.File, name string) (uint64, bool) {
	var stx unix.Statx_t
	err := unix.Statx(int(dir.Fd()), name, unix.AT_SYMLINK_NOFOLLOW|unix.AT_NO_AUTOMOUNT, unix.STATX_MNT_ID, &stx)
	if err != nil || stx.Mask&unix.STATX_MNT_ID == 0 {
		return 0, false
	}

	return stx.Mnt_id, true
}
