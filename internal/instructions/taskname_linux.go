package instructions

import (
	"os"
	"strconv"
)

// procfs may be unavailable in a container. In that case the caller
// falls back to a bounded scan of the pinned parent.
func openedPath(f *os.File) string {
	path, _ := os.Readlink("/proc/self/fd/" + strconv.FormatUint(uint64(f.Fd()), 10))

	return path
}
