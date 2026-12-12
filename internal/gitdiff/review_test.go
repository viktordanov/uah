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

func snapshot(t *testing.T, dir string, target gitdiff.ReviewTarget) *gitdiff.ReviewMap {
	t.Helper()
	got, err := gitdiff.CaptureReview(t.Context(), dir, target)
	require.NoError(t, err)
	require.Empty(t, got.Problem)
	return got
}

func TestReviewMapTargets(t *testing.T) {
	r := newRepo(t)
	src := "package a\n\nfunc keep() {}\nfunc alsoKeep() {}\nfunc old() {}\n"
	r.write("old.go", src)
	r.write("delete.go", "first\nsecond\n")
	base := r.commit("initial")
	r.git("checkout", "-q", "-b", "feature")
	r.git("mv", "old.go", "new name.go")
	r.write("new name.go", strings.ReplaceAll(src, "old", "new"))
	r.git("rm", "delete.go")
	head := r.commit("rename and edit")
	r.write("staged.go", "staged\n")
	r.git("add", "staged.go")
	r.write("new name.go", strings.ReplaceAll(src, "old", "changed"))
	r.write("notes/extra\nname", "first\nsecond")
	r.write("empty", "")
	r.write("binary", "a\x00b")
	r.git("config", "diff.noprefix", "true")
	path := func(rel string) string { return filepath.Join(r.dir, rel) }
	commit := snapshot(t, r.dir, gitdiff.ReviewTarget{Commit: head[:10]})
	assert.Equal(t, base, commit.Base)
	assert.Equal(t, head, commit.Commit)
	assert.Contains(t, commit.Description(), `"new name.go" from "old.go" +5`)
	assert.Contains(t, commit.Description(), `"delete.go" -1-2`)
	assert.NotContains(t, commit.Description(), "staged.go")
	assert.NotContains(t, commit.Description(), "extra")
	assert.True(t, commit.Overlaps(path("new name.go"), 4, 5))
	assert.True(t, commit.Overlaps(path("delete.go"), 1, 2))
	assert.False(t, commit.Overlaps(path("old.go"), 5, 5))
	assert.False(t, commit.Overlaps(path("new name.go"), 3, 4))
	assert.False(t, commit.Overlaps(path("new name.go"), 5, 1000))
	assert.False(t, commit.Overlaps("new name.go", 5, 5))
	root := snapshot(t, r.dir, gitdiff.ReviewTarget{Commit: base})
	assert.True(t, root.Overlaps(path("old.go"), 1, 5), "a root commit uses the empty tree")
	work := snapshot(t, path("notes"), gitdiff.ReviewTarget{})
	assert.Equal(t, head, work.Base)
	assert.Contains(t, work.Description(), `"staged.go" +1`)
	assert.Contains(t, work.Description(), `"notes/extra\nname" (untracked) +1-2`)
	assert.NotContains(t, work.Description(), "old.go")
	assert.True(t, work.Overlaps(path("notes/extra\nname"), 2, 2))
	assert.False(t, work.Overlaps(path("binary"), 1, 1))
	assert.False(t, work.Overlaps(path("empty"), 1, 1))
	branch := snapshot(t, r.dir, gitdiff.ReviewTarget{Branch: "main"})
	assert.Equal(t, base, branch.Base)
	assert.Contains(t, branch.Description(), `"new name.go" from "old.go" +5`)
	assert.True(t, branch.Overlaps(path("notes/extra\nname"), 1, 1))
	assert.True(t, branch.Unchanged(t.Context()))
	r.write("notes/extra\nname", "first\nalter!")
	assert.False(t, branch.Unchanged(t.Context()), "same path, line numbers and length, different bytes")
	assert.False(t, work.Unchanged(t.Context()))
	assert.True(t, commit.Unchanged(t.Context()), "a fixed commit ignores work tree updates")
}

func TestReviewMapUnbornAndMovedRefs(t *testing.T) {
	r := newRepo(t)
	r.write("x.go", "old\n")
	r.git("add", "x.go")
	r.write("new.go", "new\n")
	first := snapshot(t, r.dir, gitdiff.ReviewTarget{})
	assert.True(t, first.Overlaps(filepath.Join(r.dir, "x.go"), 1, 1))
	assert.True(t, first.Overlaps(filepath.Join(r.dir, "new.go"), 1, 1))
	r.commit("initial")
	assert.False(t, first.Unchanged(t.Context()))
	old := snapshot(t, r.dir, gitdiff.ReviewTarget{Commit: "HEAD"})
	r.write("x.go", "different\n")
	now := snapshot(t, r.dir, gitdiff.ReviewTarget{})
	r.write("x.go", "updated\n")
	assert.False(t, now.Unchanged(t.Context()), "a tracked line changed in place")
	r.commit("update")
	assert.False(t, old.Unchanged(t.Context()), "the commit reference moved")
}

func TestReviewMapBounds(t *testing.T) {
	r := newRepo(t)
	for i := range 210 {
		r.write(fmt.Sprintf("%03d-%s", i, strings.Repeat("x", 130)), "secret body")
	}
	got, err := gitdiff.CaptureReview(t.Context(), r.dir, gitdiff.ReviewTarget{})
	require.NoError(t, err)
	assert.NotEmpty(t, got.Problem)
	assert.Contains(t, got.Description(), "Partial map")
	assert.NotContains(t, got.Description(), "secret body")
	assert.Less(t, len(got.Description()), 17<<10)
	assert.False(t, got.Unchanged(t.Context()))
}

func TestReviewMapSkipsFilterAndLink(t *testing.T) {
	r := newRepo(t)
	r.write("a.txt", "before\n")
	r.commit("initial")
	r.write(".gitattributes", "*.txt filter=check\n")
	r.git("config", "filter.check.clean", "touch filter-executed && cat")
	r.git("config", "filter.check.required", "true")
	r.write("a.txt", "different\n")
	outside := filepath.Join(t.TempDir(), "target")
	require.NoError(t, os.WriteFile(outside, []byte("sensitive"), 0o600))
	link := filepath.Join(r.dir, "link")
	require.NoError(t, os.Symlink(outside, link))
	got := snapshot(t, r.dir, gitdiff.ReviewTarget{})
	assert.True(t, got.Overlaps(filepath.Join(r.dir, "a.txt"), 1, 1))
	assert.False(t, got.Overlaps(link, 1, 1))
	assert.NotContains(t, got.Description(), outside)
	require.NoError(t, os.WriteFile(outside, []byte("different"), 0o600))
	assert.True(t, got.Unchanged(t.Context()), "an external target is never opened")
	assert.NoFileExists(t, filepath.Join(r.dir, "filter-executed"))
}

func TestReviewMapMixedHunk(t *testing.T) {
	r := newRepo(t)
	r.write("x", "one\ndeleted\nkeep\nkeep2\nold\n")
	r.commit("initial")
	r.write("x", "one\nkeep\nkeep2\nnew\n")
	got := snapshot(t, r.dir, gitdiff.ReviewTarget{})
	assert.Contains(t, got.Description(), `"x" +4 -2`)
	path := filepath.Join(r.dir, "x")
	assert.True(t, got.Overlaps(path, 2, 2))
	assert.True(t, got.Overlaps(path, 4, 4))
	assert.False(t, got.Overlaps(path, 3, 3))
}

func TestReviewMapIndexAndExecutableChanges(t *testing.T) {
	r := newRepo(t)
	r.write("a", "initial\n")
	r.commit("base")
	r.write("a", "staged\n")
	r.git("add", "a")
	r.write("a", "worktree\n")
	r.write("script", "echo hello\n")
	first := snapshot(t, r.dir, gitdiff.ReviewTarget{})
	r.write("a", "different staged value\n")
	r.git("add", "a")
	r.write("a", "worktree\n")
	assert.False(t, first.Unchanged(t.Context()), "only the index changed")
	second := snapshot(t, r.dir, gitdiff.ReviewTarget{})
	require.NoError(t, os.Chmod(filepath.Join(r.dir, "script"), 0o700))
	assert.False(t, second.Unchanged(t.Context()), "only the untracked executable bit changed")
}
