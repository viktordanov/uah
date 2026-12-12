//go:build !darwin && !linux

package session

import "os"

func newCacheWatch(*os.File, int) cacheWatch { return nil }
