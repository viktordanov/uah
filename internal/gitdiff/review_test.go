package gitdiff_test

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/gitdiff"
	"github.com/viktordanov/uah/internal/patch"
)

func snapshot(t *testing.T, dir string, target gitdiff.ReviewTarget) *gitdiff.ReviewMap {
	t.Helper()
	got, err := gitdiff.CaptureReview(t.Context(), dir, target)
	require.NoError(t, err)
	require.Empty(t, got.Problem)
	return got
}

func TestReviewMapTargets(t *testing.T) {
	t.Parallel()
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

// Probe a known absent ref independently. Only an unsupported option
// permits the older Git behavior. Other Git failures fail the test.
func supportsRefExists(t *testing.T, dir string) bool {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", "show-ref", "--exists", "refs/heads/main")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	out, err := cmd.CombinedOutput()
	exit, ok := errors.AsType[*exec.ExitError](err)
	require.True(t, ok, "checking absent main: %v, %s", err, out)
	if exit.ExitCode() == 129 {
		require.Contains(t, string(out), "unknown option")
		require.Contains(t, string(out), "exists")

		return false
	}
	require.Equal(t, 2, exit.ExitCode(), string(out))

	return true
}

func TestReviewMapUnbornAndMovedRefs(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	r.write("x.go", "old\n")
	r.git("add", "x.go")
	r.write("new.go", "new\n")
	first, err := gitdiff.CaptureReview(t.Context(), r.dir, gitdiff.ReviewTarget{})
	require.NoError(t, err)
	if supportsRefExists(t, r.dir) {
		require.Empty(t, first.Problem)
		assert.Equal(t, r.git("hash-object", "-t", "tree", os.DevNull), first.Base)
		assert.True(t, first.Unchanged(t.Context()), "an unborn branch has a verifiable empty base")
		assert.True(t, first.Overlaps(filepath.Join(r.dir, "x.go"), 1, 1))
		assert.True(t, first.Overlaps(filepath.Join(r.dir, "new.go"), 1, 1))
	} else {
		assert.Contains(t, first.Problem, "HEAD")
		assert.Empty(t, first.Base)
		assert.False(t, first.Unchanged(t.Context()))
	}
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

// Map limits must be tested even on Git versions without show-ref --exists.
func repoWithEmptyBase(t *testing.T) *repo {
	t.Helper()
	r := newRepo(t)
	r.git("commit", "-q", "--allow-empty", "-m", "root")

	return r
}

func TestReviewMapBounds(t *testing.T) {
	t.Parallel()
	r := repoWithEmptyBase(t)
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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

func TestReviewMapShallowBoundary(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	r.write("a", "unchanged\nbefore\n")
	r.commit("base")
	r.write("a", "unchanged\nafter\n")
	head := r.commit("change only line two")
	shallow := filepath.Join(t.TempDir(), "shallow")
	r.git("clone", "-q", "--no-local", "--depth=1", r.dir, shallow)
	clone := &repo{t: t, dir: shallow}
	require.Equal(t, head, clone.git("rev-list", "--max-count=1", "--parents", "HEAD"))
	got, err := gitdiff.CaptureReview(t.Context(), shallow, gitdiff.ReviewTarget{Commit: "HEAD"})
	require.NoError(t, err)
	assert.Equal(t, head, got.Commit)
	assert.Empty(t, got.Base)
	assert.Contains(t, got.Problem, "first parent")
	assert.False(t, got.Overlaps(filepath.Join(shallow, "a"), 1, 1))
	assert.False(t, got.Unchanged(t.Context()))
}

func TestReviewMapRootAndMergeFirstParent(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	r.write("root", "root\n")
	base := r.commit("initial\n\nparent " + strings.Repeat("a", 40))
	root := snapshot(t, r.dir, gitdiff.ReviewTarget{Commit: base})
	assert.True(t, root.Overlaps(filepath.Join(r.dir, "root"), 1, 1), "ignore parent-like text inside a commit message")
	r.git("checkout", "-q", "-b", "topic")
	r.write("topic", "topic\n")
	r.commit("topic")
	r.git("checkout", "-q", "main")
	r.write("main", "main\n")
	first := r.commit("main")
	r.git("merge", "-q", "--no-ff", "--no-edit", "topic")
	merge := snapshot(t, r.dir, gitdiff.ReviewTarget{Commit: "HEAD"})
	assert.Equal(t, first, merge.Base)
	assert.True(t, merge.Overlaps(filepath.Join(r.dir, "topic"), 1, 1))
	assert.False(t, merge.Overlaps(filepath.Join(r.dir, "main"), 1, 1))
}

func TestReviewMapTrackedLineLimit(t *testing.T) {
	t.Parallel()
	t.Run("one hunk", func(t *testing.T) {
		r := repoWithEmptyBase(t)
		r.write("a", "kept\n")
		r.write("b", strings.Repeat("line\n", 2000))
		r.git("add", "a", "b")
		exact := snapshot(t, r.dir, gitdiff.ReviewTarget{})
		assert.True(t, exact.Overlaps(filepath.Join(r.dir, "b"), 2000, 2000))
		r.write("b", strings.Repeat("line\n", 2001))
		m, err := gitdiff.CaptureReview(t.Context(), r.dir, gitdiff.ReviewTarget{})
		require.NoError(t, err)
		assert.Contains(t, m.Problem, "limits")
		assert.Contains(t, m.Description(), "Partial map")
		assert.False(t, m.Overlaps(filepath.Join(r.dir, "b"), 2001, 2001))
		assert.False(t, m.Unchanged(t.Context()))
		d, err := gitdiff.Collect(t.Context(), r.dir)
		require.NoError(t, err)
		f := file(t, d, "b")
		assert.Equal(t, 2001, f.Added)
		assert.Equal(t, 1, f.Omitted)
		assert.Len(t, lines(f), 2000)
	})
	t.Run("multiple hunks and files", func(t *testing.T) {
		r := newRepo(t)
		middle := strings.Repeat("keep\n", 40)
		r.write("a", middle)
		r.commit("base")
		r.write("a", strings.Repeat("before\n", 1001)+middle+strings.Repeat("after\n", 1001))
		r.write("b", "next file\n")
		r.git("add", "b")
		m, err := gitdiff.CaptureReview(t.Context(), r.dir, gitdiff.ReviewTarget{})
		require.NoError(t, err)
		assert.Contains(t, m.Problem, "limits")
		assert.Contains(t, m.Description(), "Partial map", "even when the first file is oversized")
		d, err := gitdiff.Collect(t.Context(), r.dir)
		require.NoError(t, err)
		f := file(t, d, "a")
		require.Len(t, f.Hunks, 2)
		assert.Equal(t, 2002, f.Added)
		assert.Positive(t, f.Omitted)
		assert.Len(t, lines(f), 2000)
		assert.Len(t, lines(file(t, d, "b")), 1, "each file gets its own limit")
	})
}

func TestReviewMapBlankContextAndOutputOverrides(t *testing.T) {
	r := newRepo(t)
	before := "first\n\nold\n" + strings.Repeat("keep\n", 40) + "old\n"
	r.write("a", before)
	r.commit("base")
	r.write("a", strings.ReplaceAll(before, "old", "new"))
	baseline := snapshot(t, r.dir, gitdiff.ReviewTarget{})
	r.git("config", "diff.suppressBlankEmpty", "true")
	d, err := gitdiff.Collect(t.Context(), r.dir)
	require.NoError(t, err)
	assert.Contains(t, lines(file(t, d, "a")), patch.DiffLine{Kind: "+", New: 3, Text: "new"})
	for k, v := range map[string]string{
		"diff.context": "0", "diff.interHunkContext": "100", "diff.algorithm": "histogram",
		"diff.orderFile": "missing-order-file", "diff.indentHeuristic": "false",
		"diff.srcPrefix": "wrong/", "diff.dstPrefix": "prefix/", "diff.relative": "true",
	} {
		r.git("config", k, v)
	}
	t.Setenv("GIT_DIFF_OPTS", "--unified=0")
	m := snapshot(t, r.dir, gitdiff.ReviewTarget{})
	path := filepath.Join(r.dir, "a")
	assert.True(t, m.Overlaps(path, 3, 3))
	assert.False(t, m.Overlaps(path, 2, 2))
	assert.True(t, m.Overlaps(path, 1, 3), "normal context survives GIT_DIFF_OPTS")
	assert.False(t, m.Overlaps(path, 3, 14), "nearby hunks keep their separate bounds")
	assert.True(t, baseline.Unchanged(t.Context()), "format configuration cannot move the snapshot")
}

func TestReviewMapRenameLimit(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	names := []string{"a", "b"}
	for _, name := range names {
		r.write(name, strings.Repeat(name+"\n", 20)+"old\n")
	}
	r.commit("base")
	for _, name := range names {
		r.git("mv", name, "new-"+name)
		r.write("new-"+name, strings.Repeat(name+"\n", 20)+"new\n")
	}
	got := snapshot(t, r.dir, gitdiff.ReviewTarget{})
	assert.Contains(t, got.Description(), `"new-a" from "a" +21`)
	assert.Contains(t, got.Description(), `"new-b" from "b" +21`)
	r.git("config", "diff.renameLimit", "1")
	r.git("config", "diff.renames", "false")
	assert.True(t, got.Unchanged(t.Context()), "low user limits must not turn a rename into a whole-file addition")
}

func TestReviewMapUnresolvedHEAD(t *testing.T) {
	t.Parallel()
	for _, broken := range []string{"attached missing", "detached missing", "packed missing", "damaged commit", "malformed branch", "dangling branch", "blob", "tree", "non-branch"} {
		t.Run(broken, func(t *testing.T) {
			t.Parallel()
			r := newRepo(t)
			r.write("file", "tracked\n")
			head := r.commit("base")
			r.write("file", "tracked\nmodified\n")
			const branch = ".git/refs/heads/main"
			switch broken {
			case "attached missing", "detached missing", "packed missing":
				switch broken {
				case "detached missing":
					r.git("checkout", "-q", "--detach")
				case "packed missing":
					r.git("pack-refs", "--all", "--prune")
				}
				// Leave HEAD and the index intact. Only its commit object is missing.
				require.NoError(t, os.Remove(filepath.Join(r.dir, ".git", "objects", head[:2], head[2:])))
			case "damaged commit":
				path := filepath.Join(".git", "objects", head[:2], head[2:])
				require.NoError(t, os.Remove(filepath.Join(r.dir, path)))
				r.write(path, "corrupt loose object")
			case "malformed branch":
				r.write(branch, "not-an-object-id\n")
			case "dangling branch":
				r.write(branch, "ref: refs/heads/absent\n")
			case "blob":
				r.write(branch, r.git("rev-parse", "HEAD:file")+"\n")
			case "tree":
				r.write(".git/HEAD", r.git("rev-parse", "HEAD^{tree}")+"\n")
			case "non-branch":
				r.git("symbolic-ref", "HEAD", "refs/remotes/origin/absent")
			}
			m, err := gitdiff.CaptureReview(t.Context(), r.dir, gitdiff.ReviewTarget{})
			require.NoError(t, err)
			require.Contains(t, m.Problem, "HEAD")
			assert.Empty(t, m.Base)
			assert.False(t, m.Overlaps(filepath.Join(r.dir, "file"), 1, 1))
			assert.False(t, m.Unchanged(t.Context()), "two failed lookups cannot verify a review")
		})
	}
}

func TestReviewMapRootTrailingWhitespace(t *testing.T) {
	t.Parallel()
	parent, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	sibling := newRepoAt(t, filepath.Join(parent, "project"))
	sibling.write("other", "base\n")
	sibling.commit("base")
	sibling.write("other", "foreign\n")
	for name, suffix := range map[string]string{"space": " ", "tab": "\t", "newline": "\n"} {
		t.Run(name, func(t *testing.T) {
			r := newRepoAt(t, sibling.dir+suffix)
			r.write("nested/file", "before\n")
			r.commit("base")
			r.write("nested/file", "after\n")
			sub := filepath.Join(r.dir, "nested")
			root, err := gitdiff.Root(t.Context(), sub)
			require.NoError(t, err)
			require.Equal(t, r.dir, root)
			m := snapshot(t, sub, gitdiff.ReviewTarget{})
			assert.True(t, m.Overlaps(filepath.Join(sub, "file"), 1, 1))
			assert.False(t, m.Overlaps(filepath.Join(sibling.dir, "other"), 1, 1))
			sibling.write("other", "foreign "+name+"\n")
			assert.True(t, m.Unchanged(t.Context()))
			r.write("nested/file", "changed\n")
			assert.False(t, m.Unchanged(t.Context()))
		})
	}
}
