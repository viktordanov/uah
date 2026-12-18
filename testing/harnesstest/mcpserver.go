package harnesstest

import (
	"context"
	"fmt"
	"os/exec"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
)

var (
	mcpOnce sync.Once
	mcpPath string
	errMCP  error
)

// MCPServer builds the test MCP server (testing/mcpserver) once per test
// binary and returns its path.
func MCPServer(tb testing.TB) string {
	tb.Helper()
	mcpOnce.Do(func() {
		mcpPath, errMCP = built("mcpserver")
		if errMCP != nil {
			return
		}
		build := exec.CommandContext(context.Background(), "go", "build", "-o", mcpPath, "github.com/viktordanov/uah/testing/mcpserver")
		if out, err := build.CombinedOutput(); err != nil {
			errMCP = fmt.Errorf("build mcpserver: %w\n%s", err, out)
		}
	})
	require.NoError(tb, errMCP)

	return mcpPath
}
