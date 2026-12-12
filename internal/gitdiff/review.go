package gitdiff

import (
	"context"
	"crypto/sha256"
	"fmt"
	"hash"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// ReviewTarget selects a commit against its first parent, a branch's
// merge base against the work tree, or (both empty) HEAD against the work
// tree. Both work tree comparisons include untracked files.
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
	files       int
}

const (
	maxReviewMap  = 16 << 10
	maxReviewData = 8 << 20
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
		m.Problem = "no merge base for this review"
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
		m.Commit, err = git(ctx, m.root, "rev-parse", "--verify", "--end-of-options", m.target.Commit+"^{commit}")
		if err != nil {
			return "", err
		}
		m.Commit = strings.TrimSpace(m.Commit)
		parents, err := git(ctx, m.root, "rev-list", "--max-count=1", "--parents", m.Commit, "--")
		if err != nil {
			return "", err
		}
		if ids := strings.Fields(parents); len(ids) > 1 {
			m.Base = ids[1]
		} else {
			m.Base, err = emptyTree(ctx, m.root)
		}

		return "", err
	}
	head, _ := git(ctx, m.root, "rev-parse", "--verify", "--quiet", "HEAD^{commit}")
	head = strings.TrimSpace(head)
	switch {
	case m.target.Branch != "":
		m.Base, err = MergeBase(ctx, m.root, m.target.Branch)
	case head == "":
		m.Base, err = emptyTree(ctx, m.root)
	default:
		m.Base = head
	}

	return head, err
}

func (m *ReviewMap) collect(ctx context.Context, head string) error {
	sum := sha256.New()
	fmt.Fprintf(sum, "%s\x00%s\x00%s\x00%s\x00", m.root, m.Base, m.Commit, head)
	patchText, err := reviewDiff(ctx, m.root, m.Base, m.Commit)
	if err != nil {
		return err
	}
	_, _ = io.WriteString(sum, patchText)
	if !m.tracked(ctx, patchText) {
		return nil
	}
	if m.Commit == "" {
		// Staging a different change and then restoring the working copy
		// leaves the net diff identical. A reviewer can inspect the index
		// separately, so a change there must invalidate the scope too.
		index, err := reviewGit(ctx, m.root, "diff", "--cached", "--raw", "--no-abbrev", "--no-renames",
			"--no-ext-diff", "--no-textconv", "-z", m.Base, "--")
		if err != nil {
			return err
		}
		fmt.Fprintf(sum, "\x00index\x00%x", sha256.Sum256([]byte(index)))
		if err := m.untracked(ctx, sum); err != nil {
			return err
		}
	}
	copy(m.digest[:], sum.Sum(nil))

	return nil
}

// Process one file at a time through the same parser as /diff. Its
// context lines let a citation include nearby lines, but a citation
// still has to overlap an actual addition or deletion.
func (m *ReviewMap) tracked(ctx context.Context, text string) bool {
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
		files := parse(text[:end])
		if len(files) != 1 || files[0].Omitted != 0 {
			m.Problem = "the Git changes exceeded the review map limits"
			return false
		}
		if !m.addFile(files[0]) {
			return false
		}
		text = text[end:]
	}

	return true
}

func (m *ReviewMap) untracked(ctx context.Context, sum hash.Hash) error {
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
		if f.Note == NoteLarge {
			m.Problem = "untracked files exceeded the review map limits"
			return nil
		}
		remaining -= int64(len(data))
		fmt.Fprintf(sum, "\x00%s\x00%s\x00%x", path, f.Note, sha256.Sum256(data))
		if !m.addFile(f) {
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
