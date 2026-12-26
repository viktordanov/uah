package contextprep_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/contextprep"
)

// TestCurrentCheckout_AsksGitOnlyWhenARepositoryIsNear: a plain folder has
// no checkout, and finding that out starts no process. A folder below a
// repository, a link into one, a Git directory that is its own work tree,
// and one that GIT_DIR names still ask git.
func TestCurrentCheckout_AsksGitOnlyWhenARepositoryIsNear(t *testing.T) {
	t.Setenv("GIT_DIR", "") // restores it at the end
	require.NoError(t, os.Unsetenv("GIT_DIR"))
	git, err := exec.LookPath("git")
	require.NoError(t, err)
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	plain, repo := filepath.Join(root, "plain"), filepath.Join(root, "repo")
	below, link := filepath.Join(repo, "a", "b"), filepath.Join(root, "link")
	require.NoError(t, os.MkdirAll(plain, 0o700))
	require.NoError(t, os.MkdirAll(below, 0o700))
	require.NoError(t, os.Symlink(below, link))
	// Git finds the work tree of a Git directory that names itself as one.
	itself := filepath.Join(root, "itself")
	for _, args := range [][]string{
		{"init", "-q", "-b", "main", repo}, {"init", "-q", "--bare", "-b", "main", itself},
		{"-C", itself, "config", "core.bare", "false"}, {"-C", itself, "config", "core.worktree", "."},
	} {
		out, err := exec.CommandContext(t.Context(), git, args...).CombinedOutput()
		require.NoError(t, err, string(out))
	}

	// This git notes each start and then does the real one's work.
	bin, calls := filepath.Join(root, "bin"), filepath.Join(root, "calls")
	require.NoError(t, os.Mkdir(bin, 0o700))
	script := "#!/bin/sh\necho started >> '" + calls + "'\nexec '" + git + "' \"$@\"\n"
	require.NoError(t, os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o700))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	assert.Equal(t, contextprep.Checkout{Workspace: plain}, contextprep.CurrentCheckout(t.Context(), plain))
	assert.NoFileExists(t, calls, "a plain folder starts no git")

	for _, workspace := range []string{repo, below, link} {
		want := contextprep.Checkout{Workspace: workspace, Root: repo, GitDir: filepath.Join(repo, ".git"), Branch: "main"}
		assert.Equal(t, want, contextprep.CurrentCheckout(t.Context(), workspace))
	}
	assert.Equal(t, contextprep.Checkout{Workspace: itself, Root: itself, GitDir: itself, Branch: "main"}, contextprep.CurrentCheckout(t.Context(), itself))

	t.Setenv("GIT_DIR", filepath.Join(repo, ".git"))
	assert.Equal(t, "main", contextprep.CurrentCheckout(t.Context(), plain).Branch)
}
