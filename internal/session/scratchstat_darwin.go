package session

import (
	"os"
	"syscall"
	"time"
)

// statChanged is the change time (ctime) st holds.
func statChanged(st *syscall.Stat_t) time.Time { return time.Unix(st.Ctimespec.Unix()) }

// crossesMount reports whether the directory name in dir is the root of
// a mount other than dir's. On macOS every mount has its own device, which
// the callers check.
func crossesMount(*os.File, string) bool { return false }
