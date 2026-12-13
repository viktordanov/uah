//go:build !darwin && !linux

package instructions

import "os"

func openedPath(_ *os.File) string { return "" }
