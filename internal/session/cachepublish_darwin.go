package session

import "golang.org/x/sys/unix"

// Even an empty directory that appeared during registration must survive.
func publishCache(fd int, name string) error {
	return unix.RenameatxNp(fd, name, fd, goCacheName, unix.RENAME_EXCL)
}
