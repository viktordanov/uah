package gitdiff_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/gitdiff"
)

func TestReviewMapIndexRestoredWorktree(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	before := "keep\none\ntwo\nthree\nfour\nfive\nend\n"
	r.write("file", before)
	r.commit("base")
	r.write("file", "keep\nshort replacement\nend\n")
	r.git("add", "--", "file")
	r.write("file", before)
	require.Empty(t, r.git("diff", "HEAD", "--"))
	path := filepath.Join(r.dir, "file")
	got := snapshot(t, r.dir, gitdiff.ReviewTarget{})
	assert.Contains(t, got.Description(), `"file" +2 (staged)`)
	assert.Contains(t, got.Description(), `"file" +2-6 (unstaged)`)
	assert.True(t, got.Overlaps(path, 2, 2), "the staged replacement")
	assert.True(t, got.Overlaps(path, 6, 6), "the longer unstaged reversion")
	assert.False(t, got.Overlaps(path, 7, 7))
	assert.True(t, got.Unchanged(t.Context()))
	branch := snapshot(t, r.dir, gitdiff.ReviewTarget{Branch: "main"})
	assert.False(t, branch.Overlaps(path, 2, 2), "a branch review compares the net work tree")
	r.git("add", "--", "file")
	assert.False(t, got.Unchanged(t.Context()), "only the index changed")
}

func TestReviewMapIndexShiftedRename(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	before := strings.Repeat("before\n", 40) + "old\n" + strings.Repeat("after\n", 40)
	r.write("old", before)
	r.commit("base")
	r.git("mv", "--", "old", "new name")
	staged := strings.Replace(before, "old", "changed", 1)
	r.write("new name", staged)
	r.git("add", "--", "new name")
	r.write("new name", "header\n"+staged)
	m := snapshot(t, r.dir, gitdiff.ReviewTarget{})
	path := filepath.Join(r.dir, "new name")
	assert.Contains(t, m.Description(), `"new name" from "old" +41 (staged)`)
	assert.Contains(t, m.Description(), `"new name" from "old" +1 +42`)
	assert.True(t, m.Overlaps(path, 1, 1))
	assert.True(t, m.Overlaps(path, 41, 41), "staged line")
	assert.True(t, m.Overlaps(path, 42, 42), "shifted worktree line")
	assert.False(t, m.Overlaps(filepath.Join(r.dir, "old"), 41, 41))
}

func TestReviewMapIndexAddDeleteAndMode(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	r.git("config", "core.filemode", "true")
	r.write("script", "echo hi\n")
	r.write("gone", "deleted\n")
	r.commit("base")
	r.write("-added", "staged\nsecond\n")
	r.git("add", "--", "-added")
	r.git("rm", "--", "gone")
	r.git("update-index", "--chmod=+x", "--", "script")
	require.NoError(t, os.Remove(filepath.Join(r.dir, "-added")))
	r.write("gone", "restored\n")
	m := snapshot(t, r.dir, gitdiff.ReviewTarget{})
	assert.Contains(t, m.Description(), `"-added" +1-2 (staged)`)
	assert.Contains(t, m.Description(), `"-added" -1-2 (unstaged)`)
	assert.Contains(t, m.Description(), `"gone" -1`)
	assert.Contains(t, m.Description(), `"gone" (untracked) +1`)
	assert.Contains(t, m.Description(), `"script" (staged)`)
	assert.True(t, m.Overlaps(filepath.Join(r.dir, "-added"), 2, 2))
	assert.False(t, m.Overlaps(filepath.Join(r.dir, "script"), 1, 1), "no invented line for a mode change")
	r.git("update-index", "--chmod=-x", "--", "script")
	assert.False(t, m.Unchanged(t.Context()))
}

func TestReviewMapIndexGitlink(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	r.write("file", "base\n")
	base := r.commit("base")
	r.write("file", "update\n")
	head := r.commit("update")
	r.git("config", "diff.ignoreSubmodules", "all")
	// The index alone contains a gitlink. No submodule is checked out.
	r.git("update-index", "--add", "--cacheinfo", "160000,"+base+",module")
	m := snapshot(t, r.dir, gitdiff.ReviewTarget{})
	assert.Contains(t, m.Description(), `"module"`)
	r.git("update-index", "--cacheinfo", "160000,"+head+",module")
	assert.False(t, m.Unchanged(t.Context()), "the staged gitlink moved")
}

func TestReviewMapIndexConflicts(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	r.write("x", "base\n")
	base := r.commit("base")
	r.git("checkout", "-q", "-b", "topic")
	r.write("x", "theirs\n")
	theirs := r.commit("theirs")
	r.git("checkout", "-q", "main")
	r.write("x", "ours\n")
	ours := r.commit("ours")
	// Leave all three stages in the index, with the working copy at HEAD.
	r.git("read-tree", "-m", base, ours, theirs)
	require.NotEmpty(t, r.git("ls-files", "--unmerged"))
	require.Empty(t, r.git("diff", "HEAD", "--"))
	for _, content := range []string{"ours\n", "<<<<<<< HEAD\nours\n=======\ntheirs\n>>>>>>> topic\n"} {
		r.write("x", content)
		for _, target := range []gitdiff.ReviewTarget{{}, {Branch: "topic"}} {
			m, err := gitdiff.CaptureReview(t.Context(), r.dir, target)
			require.NoError(t, err)
			assert.Contains(t, m.Problem, "unresolved merge conflicts")
			assert.Contains(t, m.Description(), "Partial map")
			assert.False(t, m.Unchanged(t.Context()))
		}
	}
	fixed := snapshot(t, r.dir, gitdiff.ReviewTarget{Commit: ours})
	assert.True(t, fixed.Overlaps(filepath.Join(r.dir, "x"), 1, 1))
	r.git("add", "--", "x")
	snapshot(t, r.dir, gitdiff.ReviewTarget{})
}

func TestReviewMapIndexSharedLimits(t *testing.T) {
	t.Parallel()
	t.Run("distinct paths", func(t *testing.T) {
		r := repoWithEmptyBase(t)
		for i := range 200 {
			r.write(fmt.Sprintf("%03d", i), "one\n")
		}
		r.git("add", "-A")
		m := snapshot(t, r.dir, gitdiff.ReviewTarget{})
		assert.Equal(t, 1, strings.Count(m.Description(), `"199"`), "identical views count once")
		r.write("extra", "one\n")
		r.git("add", "--", "extra")
		require.NoError(t, os.Remove(filepath.Join(r.dir, "extra")))
		partial, err := gitdiff.CaptureReview(t.Context(), r.dir, gitdiff.ReviewTarget{})
		require.NoError(t, err)
		assert.Contains(t, partial.Problem, "limits")
	})
	t.Run("hunks per path", func(t *testing.T) {
		r := repoWithEmptyBase(t)
		r.write("extra", strings.Repeat("line\n", 1001))
		r.git("add", "--", "extra")
		require.NoError(t, os.Remove(filepath.Join(r.dir, "extra")))
		partial, err := gitdiff.CaptureReview(t.Context(), r.dir, gitdiff.ReviewTarget{})
		require.NoError(t, err)
		assert.Contains(t, partial.Problem, "limits", "1001 staged additions plus 1001 unstaged deletions")
		assert.False(t, partial.Unchanged(t.Context()))
	})
}

func TestReviewMapIndexSkipsFilters(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	r.write("file", "before\n")
	r.commit("base")
	r.write("file", "staged\n")
	r.git("add", "--", "file")
	r.write("file", "before\n")
	r.write(".gitattributes", "file filter=unsafe\n")
	r.git("config", "filter.unsafe.clean", "touch filter-executed && cat")
	r.git("config", "filter.unsafe.required", "true")
	m := snapshot(t, r.dir, gitdiff.ReviewTarget{})
	assert.True(t, m.Overlaps(filepath.Join(r.dir, "file"), 1, 1))
	assert.NoFileExists(t, filepath.Join(r.dir, "filter-executed"))
}

func TestReviewMapUntrackedLinkSharesByteLimit(t *testing.T) {
	t.Parallel()
	r := repoWithEmptyBase(t)
	data := strings.Repeat("x", 512<<10)
	for i := range 16 {
		r.write(fmt.Sprintf("%02d", i), data)
	}
	snapshot(t, r.dir, gitdiff.ReviewTarget{})
	require.NoError(t, os.Symlink("00", filepath.Join(r.dir, "last-link")))
	m, err := gitdiff.CaptureReview(t.Context(), r.dir, gitdiff.ReviewTarget{})
	require.NoError(t, err)
	require.Contains(t, m.Problem, "untracked files exceeded")
}

// Git omits the --- and +++ headers for binary and mode-only changes.
// A literal " b/" in the path is indistinguishable from a separator
// unless the two path spellings are compared.
func TestReviewMapHeaderOnlyPaths(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	r.git("config", "core.filemode", "true")
	paths := []string{"dir b/x", "mode b/x", "directory b/a b/x", "quote\" b/x", "é b/x"}
	for _, name := range paths {
		r.write(name, "old\x00")
	}
	r.commit("base")
	for _, name := range paths {
		if name == "mode b/x" {
			r.git("update-index", "--chmod=+x", "--", name)
			continue
		}
		r.write(name, "new\x00")
	}
	m := snapshot(t, r.dir, gitdiff.ReviewTarget{})
	desc := m.Description()
	for _, name := range paths {
		assert.Contains(t, desc, fmt.Sprintf("%q", name))
		assert.False(t, m.Overlaps(filepath.Join(r.dir, name), 1, 1))
	}
	assert.NotContains(t, desc, `"x"`)
	assert.True(t, m.Unchanged(t.Context()))
}

func TestReviewMapHeaderOnlyLimit(t *testing.T) {
	t.Parallel()
	r := repoWithEmptyBase(t)
	for i := range 201 {
		r.write(fmt.Sprintf("%d b/x", i), "\x00")
	}
	r.git("add", "--all")
	m, err := gitdiff.CaptureReview(t.Context(), r.dir, gitdiff.ReviewTarget{})
	require.NoError(t, err)
	assert.NotEmpty(t, m.Problem)
	assert.False(t, m.Unchanged(t.Context()))
}
