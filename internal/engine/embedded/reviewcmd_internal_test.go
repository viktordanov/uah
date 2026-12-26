package embedded

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestReviewCommandMarksDroppedOutput: output past the cap ends with a
// marker, so the reviewer never takes the kept bytes for the whole output.
func TestReviewCommandMarksDroppedOutput(t *testing.T) {
	t.Parallel()

	out, exit, err := runReviewCommand(t.Context(), reviewShell, "head -c 1048577 /dev/zero | tr '\\0' a", t.TempDir())
	require.NoError(t, err)
	require.Zero(t, exit)
	require.True(t, strings.HasSuffix(out, droppedReviewOutput))
	require.Len(t, out, maxReviewOutput+len(droppedReviewOutput))

	out, _, err = runReviewCommand(t.Context(), reviewShell, "head -c 1048576 /dev/zero | tr '\\0' a", t.TempDir())
	require.NoError(t, err)
	require.NotContains(t, out, droppedReviewOutput)
}
