package instructions

import (
	"bytes"
	"os"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

// F_GETPATH asks for the name of the open directory. The caller
// accepts only its final component, checked again under the same parent.
func openedPath(f *os.File) string {
	var buf [unix.PathMax]byte
	_, _, errno := syscall.Syscall(syscall.SYS_FCNTL, f.Fd(), syscall.F_GETPATH, uintptr(unsafe.Pointer(&buf[0])))
	if errno != 0 {
		return ""
	}
	if end := bytes.IndexByte(buf[:], 0); end >= 0 {
		return string(buf[:end])
	}

	return ""
}
