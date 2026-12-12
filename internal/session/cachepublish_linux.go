package session

import "golang.org/x/sys/unix"

// Even an empty directory that appeared during registration must survive.
func publishCache(fd int, name string) error {
	return unix.Renameat2(fd, name, fd, goCacheName, unix.RENAME_NOREPLACE)
}
