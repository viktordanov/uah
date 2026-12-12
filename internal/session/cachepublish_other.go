//go:build !darwin && !linux

package session

import "errors"

// No fallback to a rename that could replace another directory.
func publishCache(int, string) error {
	return errors.ErrUnsupported
}
