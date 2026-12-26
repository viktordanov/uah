package tomledit

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// lockWait bounds how long Lock waits, so a stuck process cannot hang uah.
const lockWait = 15 * time.Second

// Lock keeps other uah processes, and other callers in this one, from
// editing the file at path until unlock is called. Hold it from before Read
// to after Write, so each edit starts from the one before it. It locks the
// file's folder, which it creates: Write puts a new file in place of the
// old one, so a lock on the file itself would stay with the old one while
// the next process locks the new one, and a lock file beside it would show
// up in a project's repository. It is not reentrant.
//
// Some network file systems have no folder locks: macOS refuses one on SMB
// and ignores it on NFS. A folder one may not list cannot be locked either.
// The edit then goes on without the lock.
func Lock(path string) (unlock func(), err error) {
	dir, _ := filepath.Split(path) // as written: a .. after a symlink is the link's
	dir = cmp.Or(dir, ".")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("failed to create %s: %w", dir, err)
	}
	f, err := os.Open(dir)
	if errors.Is(err, fs.ErrPermission) {
		return func() {}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to lock %s: %w", path, err)
	}
	fd := int(f.Fd()) // a descriptor fits an int
	for deadline := time.Now().Add(lockWait); ; time.Sleep(5 * time.Millisecond) {
		err := syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return func() { _ = syscall.Flock(fd, syscall.LOCK_UN); _ = f.Close() }, nil
		}
		switch busy := errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EINTR); {
		case !busy:
			_ = f.Close()

			return func() {}, nil
		case time.Now().After(deadline):
			_ = f.Close()

			return nil, fmt.Errorf("%s was not changed: another uah has kept its folder locked for %s; try again", path, lockWait)
		}
	}
}
