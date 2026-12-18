package embedded

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

// syncLog syncs the session file with a barrier (F_BARRIERFSYNC): the drive
// writes every record before it ahead of anything written after it on the
// same drive, such as a command's effects in the workspace or its captured
// output under the sessions directory. F_FULLFSYNC, which Go's Sync uses,
// empties the drive's cache and costs milliseconds; a power loss may now
// drop the last records, but never an earlier one while keeping a later
// write. A crash of the process loses nothing, as the kernel holds the data.
func syncLog(f *os.File) error {
	conn, err := f.SyscallConn()
	if err != nil {
		return err //nolint:wrapcheck // as Sync returns it
	}
	var barrierErr error
	if err := conn.Control(func(fd uintptr) {
		for {
			_, barrierErr = unix.FcntlInt(fd, unix.F_BARRIERFSYNC, 0)
			if !errors.Is(barrierErr, unix.EINTR) {
				return
			}
		}
	}); err != nil {
		// Control fails only for a closed file, as Sync reports it.
		return &os.PathError{Op: "sync", Path: f.Name(), Err: os.ErrClosed}
	}
	if errors.Is(barrierErr, unix.ENOTSUP) { // a file system without barriers
		return f.Sync()
	}

	return barrierErr
}
