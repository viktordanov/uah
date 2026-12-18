package embedded

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

// syncLog syncs the session file with a barrier (F_BARRIERFSYNC): the drive
// writes every record before it ahead of anything written after it, such as
// a command's effects or its captured output. F_FULLFSYNC, which Go's Sync
// uses, empties the drive's cache and costs milliseconds; a power loss may
// now drop the last records, but never an earlier one while keeping a later
// write. A crash of the process loses nothing, as the kernel holds the data.
func syncLog(f *os.File) error {
	for {
		_, err := unix.FcntlInt(f.Fd(), unix.F_BARRIERFSYNC, 0)
		switch {
		case errors.Is(err, unix.EINTR):
			continue
		case errors.Is(err, unix.ENOTSUP): // a file system without barriers
			return f.Sync()
		}

		return err
	}
}
