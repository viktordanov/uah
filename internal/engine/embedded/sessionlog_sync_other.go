//go:build !darwin

package embedded

import "os"

// syncLog syncs the session file. Off Darwin, fsync also flushes the drive.
func syncLog(f *os.File) error { return f.Sync() }
