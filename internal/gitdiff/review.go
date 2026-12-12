package gitdiff

import (
	"context"
	"crypto/sha256"
	"fmt"
	"hash"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
)

// ReviewTarget selects a commit against its first parent, a branch's
// merge base against the work tree, or (both empty) the staged and
// unstaged changes. Both work tree comparisons include untracked files.
type ReviewTarget struct {
	Branch string
	Commit string
}

// ReviewMap carries the exact revisions used by the prompt and the
// changed lines it may cite. Only its bounded description goes to the
// model. The digest includes the content, so changing a line in place
// also invalidates the snapshot.
type ReviewMap struct {
	Base, Commit string
	Problem      string

	dir, root   string
	target      ReviewTarget
	digest      [sha256.Size]byte
	paths       map[string][]reviewRange
	description strings.Builder
}

const (
	maxReviewMap  = 16 << 10
	maxReviewData = 8 << 20
	mapLimit      = "the Git changes exceeded the review map limits"
)

// CaptureReview collects a review once, before the reviewer starts.
// A partial map is still useful guidance but never verifies the result.
func CaptureReview(ctx context.Context, dir string, target ReviewTarget) (*ReviewMap, error) {
	root, err := Root(ctx, dir)
	if err != nil {
		return nil, err
	}
	m := &ReviewMap{dir: dir, root: root, target: target, paths: make(map[string][]reviewRange)}
	head, err := m.resolve(ctx)
	if err != nil {
		return nil, err
	}
	if m.Base == "" {
		switch {
		case m.Commit != "":
			m.Problem = "the commit's first parent is unavailable"
		case m.target.Branch != "":
			m.Problem = "no merge base for this review"
		default:
			m.Problem = "could not verify the Git HEAD commit"
		}

		return m, nil
	}
	if err := m.collect(ctx, head); err != nil {
		m.Problem = "could not read the complete Git changes"
	}

	return m, nil
}

func (m *ReviewMap) resolve(ctx context.Context) (string, error) {
	var err error
	if m.target.Commit != "" {
		m.Commit, err = reviewGit(ctx, m.root, "rev-parse", "--verify", "--end-of-options", m.target.Commit+"^{commit}")
		if err != nil {
			return "", err
		}
		m.Commit = strings.TrimSpace(m.Commit)
		m.Base, err = reviewCommitBase(ctx, m.root, m.Commit)

		return "", err
	}
	head, err := reviewGit(ctx, m.root, "rev-parse", "--verify", "--quiet", "HEAD^{commit}")
	if err != nil {
		if m.target.Branch == "" && reviewUnborn(ctx, m.root) {
			m.Base, err = emptyTree(ctx, m.root)

			return "", err
		}

		return "", ctx.Err() // leave the scope unverified
	}
	head = strings.TrimSpace(head)
	if m.target.Branch != "" {
		m.Base, err = MergeBase(ctx, m.root, m.target.Branch)
	} else {
		m.Base = head
	}

	return head, err
}

// Share the limits across all views. Identical file patches are common:
// a staged-only edit is also part of the diff against HEAD. Discard these
// counters and fingerprints after building the map.
type reviewCapture struct {
	*ReviewMap

	seen      map[[sha256.Size]byte]bool
	lines     map[string]int
	remaining int
}

func (m *ReviewMap) collect(ctx context.Context, head string) error {
	sum := sha256.New()
	fmt.Fprintf(sum, "%s\x00%s\x00%s\x00%s\x00", m.root, m.Base, m.Commit, head)
	var staged bool
	if m.Commit == "" {
		var err error
		staged, err = m.index(ctx, sum)
		if err != nil || m.Problem != "" {
			return err
		}
	}
	args, err := reviewDiffArgs(ctx, m.root)
	if err != nil {
		return err
	}
	scan := reviewCapture{
		ReviewMap: m, seen: make(map[[sha256.Size]byte]bool),
		lines: make(map[string]int), remaining: maxReviewData,
	}
	for _, view := range m.views(staged) {
		text, err := reviewGit(ctx, m.root, slices.Concat(args, view.revisions, []string{"--"})...)
		if err != nil {
			return err
		}
		fmt.Fprintf(sum, "\x00%s\x00%x", view.name, sha256.Sum256([]byte(text)))
		if !scan.tracked(ctx, text, view.name) {
			return nil
		}
	}
	if m.Commit == "" {
		if err := scan.untracked(ctx, sum); err != nil {
			return err
		}
		if m.Problem == "" && !cleanSubmodules(ctx, m.root, sum) {
			m.Problem = "a submodule has local changes or could not be verified"
		}
	}
	copy(m.digest[:], sum.Sum(nil))

	return nil
}

// An unresolved index can have a clean-looking work tree, even when
// compared to HEAD. Check the index directly before trusting any diff.
func (m *ReviewMap) index(ctx context.Context, sum hash.Hash) (bool, error) {
	unmerged, err := reviewGit(ctx, m.root, "ls-files", "--unmerged", "-z", "--")
	if err != nil {
		return false, err
	}
	if unmerged != "" {
		m.Problem = "the Git index contains unresolved merge conflicts"

		return false, nil
	}
	raw, err := reviewGit(ctx, m.root, "diff", "--cached", "--raw", "--no-abbrev", "--no-renames",
		"--no-color", "--no-ext-diff", "--no-textconv", "--no-relative",
		"--submodule=short", "--ignore-submodules=dirty", "-O"+os.DevNull, "-z", m.Base, "--")
	if err != nil {
		return false, err
	}
	fmt.Fprintf(sum, "\x00index\x00%x", sha256.Sum256([]byte(raw)))

	return raw != "", nil
}

type reviewView struct {
	name      string
	revisions []string
}

// Keep the net line numbers, including shifts caused by unstaged edits.
// The uncommitted target also covers both sides of the index separately:
// one change can undo another, leaving no net change at all.
func (m *ReviewMap) views(staged bool) []reviewView {
	if m.Commit != "" {
		return []reviewView{{revisions: []string{m.Base, m.Commit}}}
	}
	views := []reviewView{{revisions: []string{m.Base}}}
	if staged && m.target.Branch == "" {
		views = append(views, reviewView{name: "staged", revisions: []string{"--cached", m.Base}}, reviewView{name: "unstaged"})
	}

	return views
}

// Process one file at a time through the same parser as /diff. Its
// context lines let a citation include nearby lines, but a citation
// still has to overlap an actual addition or deletion.
func (m *reviewCapture) tracked(ctx context.Context, text, view string) bool {
	if strings.Contains(text, "\ndiff --cc ") || strings.Contains(text, "\ndiff --combined ") {
		m.Problem = "unsupported or conflicted Git diff"

		return false
	}
	for text != "" {
		if !strings.HasPrefix(text, "diff --git ") || ctx.Err() != nil {
			m.Problem = "unsupported or conflicted Git diff"
			return false
		}
		end := len(text)
		if i := strings.Index(text, "\ndiff --git "); i >= 0 {
			end = i + 1
		}
		if !m.trackedFile(text[:end], view) {
			return false
		}
		text = text[end:]
	}

	return true
}

func (m *reviewCapture) trackedFile(text, view string) bool {
	key := sha256.Sum256([]byte(text))
	if m.seen[key] {
		return true
	}
	m.seen[key] = true
	m.remaining -= len(text)
	if m.remaining < 0 {
		m.Problem = mapLimit

		return false
	}
	files := parse(text)
	if len(files) != 1 || files[0].Omitted != 0 {
		m.Problem = mapLimit

		return false
	}

	return m.addFile(files[0], view)
}

func (m *reviewCapture) untracked(ctx context.Context, sum hash.Hash) error {
	list, err := reviewGit(ctx, m.root, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil || list == "" {
		return err
	}
	root, err := os.OpenRoot(m.root)
	if err != nil {
		return err
	}
	defer root.Close()
	remaining := int64(maxReviewData)
	for path := range strings.SplitSeq(list, "\x00") {
		if path == "" {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		f, data, err := reviewUntracked(root, path, min(maxUntrackedBytes, remaining), sum)
		if err != nil {
			return err
		}
		if f.Note == NoteLarge || int64(len(data)) > remaining {
			m.Problem = "untracked files exceeded the review map limits"
			return nil
		}
		remaining -= int64(len(data))
		fmt.Fprintf(sum, "\x00%s\x00%s\x00%x", path, f.Note, sha256.Sum256(data))
		if !m.addFile(f, "") {
			return nil
		}
	}

	return nil
}

// Read only ordinary files below the repository root. Nonblocking and
// no-follow opens also handle a replacement after Lstat.
func reviewUntracked(root *os.Root, path string, limit int64, sum hash.Hash) (File, []byte, error) {
	f := File{Untracked: true, Op: opAdd, Path: path}
	info, err := root.Lstat(path)
	if err != nil {
		return f, nil, err
	}
	fmt.Fprintf(sum, "\x00mode=%o", info.Mode()&0o111)
	if info.Mode()&os.ModeSymlink != 0 {
		f.Note = "symbolic link"
		target, err := root.Readlink(path)
		return f, []byte(target), err
	}
	if !info.Mode().IsRegular() {
		return f, nil, os.ErrInvalid
	}
	if info.Size() > limit {
		f.Note = NoteLarge
		return f, nil, nil
	}
	file, err := root.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return f, nil, err
	}
	defer file.Close()
	if current, err := file.Stat(); err != nil || !os.SameFile(info, current) {
		return f, nil, os.ErrInvalid
	}
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return f, nil, err
	}
	if int64(len(data)) != info.Size() {
		return f, nil, os.ErrInvalid
	}
	if len(data) > 0 {
		lines := 0
		for _, c := range data {
			if c == '\n' {
				lines++
			}
			if c == 0 {
				f.Note = NoteBinary
				return f, data, nil
			}
		}
		if data[len(data)-1] != '\n' {
			lines++
		}
		f.Added = lines
	}

	return f, data, nil
}

// Unchanged rechecks the same target, including symbolic references and
// the selected merge base. Findings use the original map in either case.
func (m *ReviewMap) Unchanged(ctx context.Context) bool {
	if m.Problem != "" {
		return false
	}
	now, err := CaptureReview(ctx, m.dir, m.target)
	return err == nil && now.Problem == "" && now.digest == m.digest
}

// Overlaps checks the absolute path and an inclusive line range without
// opening any path supplied by the reviewer.
func (m *ReviewMap) Overlaps(path string, start, end int) bool {
	if start < 1 || end < start || !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return false
	}
	for _, r := range m.paths[path] {
		if start <= r.last && end >= r.first && start >= r.low && end <= r.high {
			return true
		}
	}

	return false
}
