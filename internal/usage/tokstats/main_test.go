package tokstats_test

import (
	"os"
	"testing"

	"github.com/viktordanov/uah/testing/harnesstest"
)

// TestMain removes the binaries harnesstest builds for the tests.
func TestMain(m *testing.M) { os.Exit(harnesstest.Main(m)) }
