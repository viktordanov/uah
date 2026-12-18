package session

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCrossesMount(t *testing.T) {
	t.Parallel()
	root, err := os.Open("/")
	require.NoError(t, err)
	defer root.Close()
	if _, ok := mountID(root, "."); !ok {
		t.Skip("no STATX_MNT_ID before Linux 5.8")
	}
	assert.True(t, crossesMount(root, "proc"), "/proc is a mount of its own")
	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, "sub"), 0o700))
	f, err := os.Open(dir)
	require.NoError(t, err)
	defer f.Close()
	assert.False(t, crossesMount(f, "sub"))
}
