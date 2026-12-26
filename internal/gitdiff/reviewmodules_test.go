package gitdiff_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/gitdiff"
)

// Build a local gitlink without fetching anything or relying on a
// .gitmodules file. An initialized checkout has its own settings.
func addCheckout(t *testing.T, parent *repo, path string) *repo {
	t.Helper()
	child := newRepoAt(t, filepath.Join(parent.dir, path))
	child.write("file", "original\n")
	id := child.commit("subproject")
	parent.git("update-index", "--add", "--cacheinfo", "160000,"+id+","+path)
	parent.git("commit", "-q", "-m", "add subproject")
	return child
}

func TestReviewDirtySubmodule(t *testing.T) {
	t.Parallel()
	for _, change := range []string{"tracked", "untracked", "staged", "nested", "filter"} {
		t.Run(change, func(t *testing.T) {
			t.Parallel()
			r := newRepo(t)
			sub := addCheckout(t, r, "dir b/inner")
			if change == "nested" {
				sub = addCheckout(t, sub, "child\nstore")
				r.commit("update parent")
			}
			r.git("config", "diff.ignoreSubmodules", "all")
			sub.git("config", "status.showUntrackedFiles", "no")
			current := snapshot(t, r.dir, gitdiff.ReviewTarget{})
			branch := snapshot(t, r.dir, gitdiff.ReviewTarget{Branch: "main"})
			commit := snapshot(t, r.dir, gitdiff.ReviewTarget{Commit: "HEAD"})
			switch change {
			case "tracked", "nested":
				sub.write("file", "a local edit\n")
			case "untracked":
				sub.write("extra", "extra\n")
			case "staged":
				sub.write("file", "staged\n")
				sub.git("add", "file")
				sub.write("file", "original\n")
			case "filter":
				sub.git("config", "filter.check.clean", "touch filter-executed && cat")
				sub.git("config", "filter.check.required", "true")
				sub.write(".gitattributes", "file filter=check\n")
				sub.write("file", "changed\n")
			}
			for _, target := range []gitdiff.ReviewTarget{{}, {Branch: "main"}} {
				got, err := gitdiff.CaptureReview(t.Context(), r.dir, target)
				require.NoError(t, err)
				assert.Contains(t, got.Problem, "submodule")
				assert.False(t, got.Unchanged(t.Context()))
			}
			assert.False(t, current.Unchanged(t.Context()))
			assert.False(t, branch.Unchanged(t.Context()))
			assert.True(t, commit.Unchanged(t.Context()), "a fixed commit ignores local edits")
			_, err := os.Stat(filepath.Join(sub.dir, "filter-executed"))
			assert.ErrorIs(t, err, os.ErrNotExist)
		})
	}
}

func TestReviewCleanSubmoduleMove(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	sub := addCheckout(t, r, "module")
	before := snapshot(t, r.dir, gitdiff.ReviewTarget{})
	sub.write("file", "new revision\n")
	sub.commit("move")
	m := snapshot(t, r.dir, gitdiff.ReviewTarget{})
	assert.Contains(t, m.Description(), `"module"`)
	assert.False(t, before.Unchanged(t.Context()))
	assert.True(t, m.Unchanged(t.Context()))
}

func TestReviewUninitializedSubmodule(t *testing.T) {
	t.Parallel()
	r := repoWithEmptyBase(t)
	id := r.git("rev-parse", "HEAD")
	r.git("update-index", "--add", "--cacheinfo", "160000,"+id+",module")
	require.NoError(t, os.Mkdir(filepath.Join(r.dir, "module"), 0o700))
	m := snapshot(t, r.dir, gitdiff.ReviewTarget{})
	assert.True(t, m.Unchanged(t.Context()))
	r.write("module/local", "unrepresented contents")
	assert.False(t, m.Unchanged(t.Context()))
}

func TestReviewSubmoduleLosesRevision(t *testing.T) {
	t.Parallel()
	for _, state := range []string{"uninitialized", "unborn", "moved"} {
		t.Run(state, func(t *testing.T) {
			t.Parallel()
			r := newRepo(t)
			sub := addCheckout(t, r, "module")
			// Recheck the checkout independently, even if a worktree
			// optimization hides the revision change from git diff.
			r.git("update-index", "--assume-unchanged", "module")
			before := snapshot(t, r.dir, gitdiff.ReviewTarget{})
			switch state {
			case "moved":
				sub.write("file", "new revision\n")
				sub.commit("move")
			case "uninitialized", "unborn":
				require.NoError(t, os.Rename(sub.dir, filepath.Join(t.TempDir(), "prior")))
				require.NoError(t, os.Mkdir(sub.dir, 0o700))
				if state == "unborn" {
					newRepoAt(t, sub.dir)
					m, err := gitdiff.CaptureReview(t.Context(), r.dir, gitdiff.ReviewTarget{})
					require.NoError(t, err)
					assert.Contains(t, m.Problem, "submodule")
				} else {
					snapshot(t, r.dir, gitdiff.ReviewTarget{})
				}
			}
			assert.False(t, before.Unchanged(t.Context()), "checkout identity changed")
		})
	}
}
