//go:build !darwin

package session

import "os"

// Linux inotify can miss memory-mapped writes. Check every stamp on
// platforms without a suitable change signal for the whole interval.
func newCacheWatch(*os.File, int) cacheWatch { return nil }
