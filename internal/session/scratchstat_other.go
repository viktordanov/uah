//go:build !darwin && !linux

package session

import (
	"os"
	"syscall"
	"time"
)

// statChanged is the change time (ctime) st holds; unknown here.
func statChanged(*syscall.Stat_t) time.Time { return time.Time{} }

// crossesMount reports whether the directory name in dir is the root of
// a mount other than dir's; unknown here, past the callers' device check.
func crossesMount(*os.File, string) bool { return false }
