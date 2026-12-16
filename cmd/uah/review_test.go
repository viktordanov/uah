package main_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/testing/fakellm"
)

// reviewAnswer is a reviewer's answer in Codex's format.
const reviewAnswer = `{"findings":[{"title":"[P1] Check the error","body":"It is dropped.","confidence_score":0.8,"priority":1,
"code_location":{"absolute_file_path":"/w/a.go","line_range":{"start":3,"end":4}}}],
"overall_correctness":"patch is incorrect","overall_explanation":"One bug.","overall_confidence_score":0.7}`

// branchRepo makes dir a git repository with a commit on main and one on
// feature, checked out, and returns main's commit.
func branchRepo(t *testing.T, dir string) string {
	t.Helper()
	git := func(args ...string) string {
		cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@localhost"}, args...)...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, string(out))

		return strings.TrimSpace(string(out))
	}
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.go"), []byte("package a\n"), 0o644))
	git("init", "-q", "-b", "main")
	git("add", "-A")
	git("commit", "-q", "-m", "first")
	base := git("rev-parse", "HEAD")
	git("checkout", "-q", "-b", "feature")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.go"), []byte("package a\n\nfunc A() {}\n"), 0o644))
	git("commit", "-q", "-am", "add A")

	return base
}

// TestReviewCommand runs `uah review --base main` headless: the reviewer
// gets Codex's branch prompt with the merge base, the review goes to
// stdout with its counts, verdict, confidence, and sorted findings (plain
// text off a terminal), and its shaped steps, verdict, model, effort, and
// tokens to stderr; -o writes Codex's text, and --json prints the
// findings with what the review ran on and used.
func TestReviewCommand(t *testing.T) {
	t.Parallel()
	llm := fakellm.New(t)
	e, env := modelEnv(t, llm)
	path := filepath.Join(e.Workspace, "a.go")
	answer := strings.NewReplacer("/w/a.go", path, `"end":4`, `"end":3`).Replace(reviewAnswer)
	llm.Route("Review the code changes against the base branch 'main'",
		fakellm.Reply{Commands: []string{"echo looked"}}, fakellm.Reply{Text: answer},
		fakellm.Reply{Commands: []string{"echo again"}}, fakellm.Reply{Text: answer},
	)
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	base := branchRepo(t, e.Workspace)
	out := filepath.Join(t.TempDir(), "review.md")

	res := uahWith(t, env, "", "review", "-C", e.Workspace, "-e", "xhigh", "--base", "main", "-o", out)

	require.Equal(t, 0, res.code, res.stderr)
	assert.Regexp(t, `^REVIEW  changes against 'main'\n        1 finding \(1 P1\) · ✗ patch is incorrect · confidence 70% · [0-9]+s · \S+ xhigh · [0-9.]+k? tokens\n\n`+
		`One bug\.\n\nP1  Check the error  80%\n    a\.go:3\n    It is dropped\.\n$`, res.stdout, "plain text, not a terminal")
	data, err := os.ReadFile(out)
	require.NoError(t, err)
	assert.Equal(t, "One bug.\n\nReview comment:\n\n- [P1] Check the error — "+path+":3-3\n  It is dropped.", string(data), "-o writes Codex's text")
	assert.Contains(t, res.stderr, "uah review · changes against 'main' · ")
	assert.Contains(t, res.stderr, "→ RAN     echo looked", "the reviewer's steps, shaped")
	assert.Regexp(t, `review: 1 finding \(1 P1\) · ✗ patch is incorrect · confidence 70% · [0-9.]+s · \S+, effort xhigh · [0-9,]+ in \([0-9,]+ cached\) · [0-9,]+ out tokens`, res.stderr)
	req := lastRequest(t, llm)
	require.NotEmpty(t, req.UserTexts)
	assert.Contains(t, req.UserTexts[0], "The merge base commit for this comparison is "+base)
	assert.Equal(t, "xhigh", req.Effort)

	res = uahWith(t, env, "", "review", "-C", e.Workspace, "--json", "-q", "--base", "main")

	require.Equal(t, 0, res.code, res.stderr)
	assert.Empty(t, res.stderr)
	var doc struct {
		Target, Status, Model, Effort string
		Usage                         struct{ Input, Output int64 }
		Findings                      []struct{ Title string }
		Verdict                       string `json:"overall_correctness"`
	}
	require.NoError(t, json.Unmarshal([]byte(res.stdout), &doc), res.stdout)
	assert.Equal(t, "changes against 'main'", doc.Target)
	assert.Equal(t, "ok", doc.Status)
	assert.NotEmpty(t, doc.Model)
	assert.Equal(t, "high", doc.Effort)
	assert.Positive(t, doc.Usage.Input)
	assert.Positive(t, doc.Usage.Output)
	require.Len(t, doc.Findings, 1)
	assert.Equal(t, "[P1] Check the error", doc.Findings[0].Title)
	assert.Equal(t, "patch is incorrect", doc.Verdict)
}

// TestReviewCommandInstructions sends the text after a target to the
// reviewer as the user's extra instructions, after Codex's prompt for the
// target, in the same message (ledger item 166; Codex refuses this), and
// reads them from stdin with -.
func TestReviewCommandInstructions(t *testing.T) {
	t.Parallel()
	llm := fakellm.New(t)
	llm.Route("Review the code changes against the base branch 'main'", fakellm.Reply{Text: reviewAnswer}, fakellm.Reply{Text: reviewAnswer}, fakellm.Reply{Text: reviewAnswer})
	e, env := modelEnv(t, llm)
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	base := branchRepo(t, e.Workspace)

	res := uahWith(t, env, "", "review", "-C", e.Workspace, "--json", "--base", "main", "focus on", "the parser")

	require.Equal(t, 0, res.code, res.stderr)
	assert.Contains(t, res.stderr, "uah review · changes against 'main': focus on the parser · ")
	req := lastRequest(t, llm)
	require.NotEmpty(t, req.UserTexts)
	assert.Contains(t, req.UserTexts[0], "Review the code changes against the base branch 'main'. The merge base commit for this comparison is "+base+
		". Run `git diff "+base+"` to inspect the changes relative to main. Provide prioritized, actionable findings.\n\n")
	assert.Contains(t, req.UserTexts[0], `"a.go" +2-3`)
	assert.True(t, strings.HasSuffix(req.UserTexts[0], "Additional review instructions from the user:\nfocus on the parser"))
	var doc struct{ Target, Instructions string }
	require.NoError(t, json.Unmarshal([]byte(res.stdout), &doc), res.stdout)
	assert.Equal(t, "changes against 'main'", doc.Target)
	assert.Equal(t, "focus on the parser", doc.Instructions)

	res = uahWith(t, env, "skip the docs\nand the tests\n", "review", "-C", e.Workspace, "-q", "--base", "main", "-")

	require.Equal(t, 0, res.code, res.stderr)
	assert.True(t, strings.HasSuffix(lastRequest(t, llm).UserTexts[0], "Additional review instructions from the user:\nskip the docs\nand the tests"))

	res = uahWith(t, env, "rule 1\nrule 2\n", "review", "-C", e.Workspace, "-q", "--base", "main", "-", "check", "these")
	require.Zero(t, res.code, res.stderr)
	assert.True(t, strings.HasSuffix(lastRequest(t, llm).UserTexts[0], "Additional review instructions from the user:\ncheck these\n\nrule 1\nrule 2"))
}

// A newly initialized repository has a main branch name but no merge
// base. Its unverified result still belongs to the interactive parent.
func TestReviewCommandEmptyRepository(t *testing.T) {
	t.Parallel()
	llm := fakellm.New(t, fakellm.Reply{Text: reviewClean})
	e, env := modelEnv(t, llm)
	initRepo := exec.Command("git", "init", "-q", "-b", "main", e.Workspace)
	output, err := initRepo.CombinedOutput()
	require.NoError(t, err, string(output))
	res := uahWith(t, env, "", "review", "-C", e.Workspace, "--base", "main", "--model", "gpt-6.2-sol", "--effort", "max", "--adaptive-effort", "off")
	require.Equal(t, 0, res.code, res.stderr)
	assert.Contains(t, res.stderr, "no merge base for this review")
	assert.NotContains(t, res.stderr, "fix the findings")
	parents, err := session.WithHistory(e.StateDir, nil)
	require.NoError(t, err)
	visible := session.Interactive(parents)
	require.Len(t, visible, 1)
	parent := visible[0]
	assert.Equal(t, session.SourceReview, parent.Source)
	assert.Equal(t, "changes against 'main'", parent.FirstPrompt)
	assert.True(t, parent.Held)
	assert.Contains(t, res.stderr, "continue: uah resume "+parent.ID)
	assert.Len(t, llm.Requests(), 1)
}

// TestReviewCommandFailedNamesNoReviewer: a review that fails before its
// reviewer opens (no repository for --base) names no reviewer session and
// offers nothing to continue.
func TestReviewCommandFailedNamesNoReviewer(t *testing.T) {
	t.Parallel()
	llm := fakellm.New(t)
	e, env := modelEnv(t, llm)
	env = append(env, "GIT_CEILING_DIRECTORIES="+filepath.Dir(e.Workspace))

	res := uahWith(t, env, "", "review", "-C", e.Workspace, "--json", "--base", "main")

	assert.Equal(t, 1, res.code, res.stderr)
	var doc struct {
		Status            string
		SessionID         string `json:"session_id"`
		ReviewerSessionID string `json:"reviewer_session_id"`
	}
	require.NoError(t, json.Unmarshal([]byte(res.stdout), &doc), res.stdout)
	assert.Equal(t, "failed", doc.Status)
	assert.Empty(t, doc.SessionID, "no findings wait in it")
	assert.Empty(t, doc.ReviewerSessionID, "the reviewer never opened")
	assert.NotContains(t, res.stderr, "continue:")
	assert.Empty(t, llm.Requests())
}

// TestReviewCommandUsage refuses what Codex refuses: no target, two
// targets, --title without --commit, and empty instructions; and a session
// to resume. Instructions with a target are not refused (ledger item 166).
func TestReviewCommandUsage(t *testing.T) {
	t.Parallel()
	_, env := fakeEnv(t)
	for name, args := range map[string][]string{
		"no target":                 {"review"},
		"two targets":               {"review", "--uncommitted", "--base", "main"},
		"two targets, instructions": {"review", "--commit", "abc", "--uncommitted", "look at errors"},
		"title alone":               {"review", "--title", "Fix it", "--uncommitted"},
		"empty stdin":               {"review", "-"},
		"empty stdin with a target": {"review", "--base", "main", "-"},
		"a session":                 {"review", "-s", "abc", "--uncommitted"},
	} {
		res := uahWith(t, env, "", args...)
		assert.Equal(t, 2, res.code, name)
		assert.Equal(t, 1, strings.Count(res.stderr, "\n"), name+": "+res.stderr)
	}
}

// TestReviewCommandContinues hands a one-off review to a session that
// continues (ledger item 166): stderr names the session that keeps the
// findings and how to continue it, --json carries both session IDs, and
// uah exec -s <id> or --last sends the findings with the next message.
// The reviewer's own session is refused, since it would resume with
// write tools.
func TestReviewCommandContinues(t *testing.T) {
	t.Parallel()
	llm := fakellm.New(t)
	llm.Route("Review the code changes against the base branch 'main'", fakellm.Reply{Text: reviewAnswer}, fakellm.Reply{Text: reviewAnswer})
	llm.Route("fix the findings", fakellm.Reply{Text: "fixed"}, fakellm.Reply{Text: "fixed again"})
	e, env := modelEnv(t, llm)
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	branchRepo(t, e.Workspace)

	res := uahWith(t, env, "", "review", "-C", e.Workspace, "--base", "main", "focus on A")

	require.Equal(t, 0, res.code, res.stderr)
	m := regexp.MustCompile(`session (\S+) · continue: uah resume (\S+)\n$`).FindStringSubmatch(res.stderr)
	require.NotNil(t, m, res.stderr)
	assert.Equal(t, m[1], m[2])
	picker := func() session.Info {
		t.Helper()
		infos, err := session.Sessions(e.StateDir)
		require.NoError(t, err)
		infos, err = session.WithHistory(e.StateDir, infos)
		require.NoError(t, err)
		list := session.Interactive(infos)
		require.Len(t, list, 1, "the parent alone belongs in the picker")
		assert.Equal(t, m[1], list[0].ID)
		assert.Equal(t, "review", list[0].Source)
		assert.Equal(t, "changes against 'main': focus on A", list[0].FirstPrompt)

		return list[0]
	}
	assert.True(t, picker().Held)
	res = uahWith(t, env, "", "exec", "-C", e.Workspace, "-s", m[1], "fix the findings")
	require.Equal(t, 0, res.code, res.stderr)
	req := lastRequest(t, llm)
	require.Len(t, req.UserTexts, 2, "the review, then the message")
	assert.Contains(t, req.UserTexts[0], "User initiated a review task")
	assert.Contains(t, req.UserTexts[0], "Check the error")
	assert.Equal(t, "fix the findings", req.UserTexts[1])
	assert.False(t, picker().Held, "the review keeps its title after the first follow-up")

	res = uahWith(t, env, "acceptance\ncriteria", "review", "-", "-C", e.Workspace, "--json", "-q", "--base", "main", "check")

	require.Equal(t, 0, res.code, res.stderr)
	var doc struct {
		SessionID         string `json:"session_id"`
		ReviewerSessionID string `json:"reviewer_session_id"`
		Instructions      string
	}
	require.NoError(t, json.Unmarshal([]byte(res.stdout), &doc), res.stdout)
	assert.Equal(t, "check\n\nacceptance\ncriteria", doc.Instructions)
	require.NotEmpty(t, doc.SessionID)
	assert.NotEqual(t, m[1], doc.SessionID)
	assert.True(t, strings.HasPrefix(doc.ReviewerSessionID, "subagent-"), doc.ReviewerSessionID)
	n := len(llm.Requests())
	res = uahWith(t, env, "", "exec", "-C", e.Workspace, "-s", doc.ReviewerSessionID, "why is the P1 a bug?")
	assert.Equal(t, 2, res.code, res.stderr)
	assert.Contains(t, res.stderr, "is a /review's reviewer, which cannot be resumed")
	assert.Contains(t, res.stderr, "Session "+doc.SessionID+" ran the review")
	assert.Contains(t, res.stderr, "continue there: uah resume "+doc.SessionID)
	assert.Len(t, llm.Requests(), n, "no model call")

	res = uahWith(t, env, "keep A", "exec", "-", "-C", e.Workspace, "--last", "fix the findings")
	require.Equal(t, 0, res.code, res.stderr)
	req = lastRequest(t, llm)
	require.Len(t, req.UserTexts, 2, "--last finds the review's session, which never ran")
	assert.Contains(t, req.UserTexts[0], "User initiated a review task")
	assert.Equal(t, "fix the findings\n\nkeep A", req.UserTexts[1])

	llm.Route("Review the code changes against the base branch 'main'", fakellm.Reply{Text: reviewAnswer}, fakellm.Reply{Text: reviewAnswer})
	other := t.TempDir()
	res = uahWith(t, env, "", "review", "-C", e.Workspace, "--state-dir", other, "--base", "main")
	require.Equal(t, 0, res.code, res.stderr)
	m = regexp.MustCompile(`continue: uah resume --state-dir (\S+) (\S+)\n$`).FindStringSubmatch(res.stderr)
	require.NotNil(t, m, "another state directory is named: %s", res.stderr)
	res = uahWith(t, env, "", "exec", "-C", e.Workspace, "--state-dir", m[1], "-s", m[2], "fix the findings")
	require.Equal(t, 0, res.code, res.stderr)

	res = uahWith(t, env, "", "review", "-C", e.Workspace, "--ephemeral", "--json", "--base", "main")
	require.Equal(t, 0, res.code, res.stderr)
	assert.NotContains(t, res.stderr, "continue:", "an ephemeral review keeps no session")
	assert.NotContains(t, res.stdout, "session_id")
}
