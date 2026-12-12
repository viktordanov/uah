package main_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/testing/fakellm"
)

const reviewClean = `{"findings":[],"overall_correctness":"patch is correct","overall_explanation":"Clean.","overall_confidence_score":0.95}`

type checkedReview struct {
	Status, Validity, Model, Effort string
	Reason                          string `json:"validity_reason"`
	Raw                             string `json:"raw_response"`
	Verdict                         string `json:"overall_correctness"`
	Findings                        []json.RawMessage
}

// Exercise both exit policies against real Git history through the compiled
// command, including an untracked file in the scope sent to the reviewer.
func TestReviewCommandValidity(t *testing.T) {
	t.Parallel()
	llm := fakellm.New(t)
	e, env := modelEnv(t, llm)
	branchRepo(t, e.Workspace)
	path := filepath.Join(e.Workspace, "x.go")
	writeFile(t, path, "package x\n\nfunc Broken() {}\n")
	answer := strings.NewReplacer("/w/a.go", path, `"end":4`, `"end":3`).Replace(reviewAnswer)
	for _, c := range []struct {
		reply    string
		strict   bool
		code     int
		validity string
		findings int
	}{
		{"[P1] There is a bug in x.go", false, 0, "incomplete", 0},
		{"[P1] There is a bug in x.go", true, 3, "incomplete", 0},
		{"{}", true, 3, "incomplete", 0},
		{reviewAnswer, true, 3, "incomplete", 1},
		{strings.ReplaceAll(answer, `"end":3`, `"end":900`), true, 3, "incomplete", 1},
		{reviewClean, true, 0, "valid", 0},
		{answer, true, 0, "valid", 1},
	} {
		llm.Script(fakellm.Reply{Text: c.reply})
		args := []string{"review", "-C", e.Workspace, "--uncommitted", "--ephemeral", "--json"}
		if c.strict {
			args = append(args, "--strict")
		}
		res := uahWith(t, env, "", args...)
		require.Equal(t, c.code, res.code, res.stderr)
		var doc checkedReview
		require.NoError(t, json.Unmarshal([]byte(res.stdout), &doc), res.stdout)
		assert.Equal(t, "ok", doc.Status)
		assert.Equal(t, c.validity, doc.Validity)
		assert.Equal(t, c.reply, doc.Raw)
		assert.Len(t, doc.Findings, c.findings)
		if c.validity != "valid" {
			assert.NotEmpty(t, doc.Reason)
			assert.Contains(t, res.stderr, "incomplete review")
			assert.NotContains(t, res.stderr, "no findings")
		}
		prompt := lastRequest(t, llm).UserTexts[0]
		assert.Contains(t, prompt, `"x.go" (untracked) +1-3`)
		assert.NotContains(t, prompt, "func Broken")
	}
	assert.Len(t, llm.Requests(), 7, "one answer per review")
}

func TestReviewCommandUnverified(t *testing.T) {
	t.Parallel()
	llm := fakellm.New(t)
	e, env := modelEnv(t, llm)
	branchRepo(t, e.Workspace)
	path := filepath.Join(e.Workspace, "x.go")
	writeFile(t, path, "package x\n")
	llm.Script(fakellm.Reply{From: func(fakellm.Request) fakellm.Reply {
		assert.NoError(t, os.WriteFile(path, []byte("package y\n"), 0o600))
		return fakellm.Reply{Text: reviewClean}
	}}, fakellm.Reply{Text: reviewClean})
	for _, target := range []string{"--uncommitted", "check the whole repository"} {
		res := uahWith(t, env, "", "review", "-C", e.Workspace, "--json", "--strict", target)
		require.Equal(t, 3, res.code, res.stderr)
		var doc checkedReview
		require.NoError(t, json.Unmarshal([]byte(res.stdout), &doc))
		assert.Equal(t, "ok", doc.Status)
		assert.Equal(t, "unverified", doc.Validity)
		assert.NotEmpty(t, doc.Reason)
		assert.Equal(t, "patch is correct", doc.Verdict)
		assert.Contains(t, res.stderr, "unverified review")
		assert.NotContains(t, res.stderr, "✓")
		assert.NotContains(t, res.stderr, "no findings")
	}
}

func TestReviewCommandIncompleteContinuation(t *testing.T) {
	t.Parallel()
	const reply = "[P1] Check the missing error."
	llm := fakellm.New(t, fakellm.Reply{Text: reply}, fakellm.Reply{Text: "received"})
	e, env := modelEnv(t, llm)
	branchRepo(t, e.Workspace)
	out := filepath.Join(t.TempDir(), "review.md")
	res := uahWith(t, env, "", "review", "-C", e.Workspace, "--base", "main", "--strict", "-o", out)
	require.Equal(t, 3, res.code, res.stderr)
	assert.Contains(t, res.stdout, "incomplete review")
	assert.NotContains(t, res.stdout, "no findings")
	data, err := os.ReadFile(out)
	require.NoError(t, err)
	assert.Contains(t, string(data), "incomplete review")
	assert.Contains(t, string(data), reply)
	res = uahWith(t, env, "", "exec", "-C", e.Workspace, "--last", "check the reviewer")
	require.Equal(t, 0, res.code, res.stderr)
	req := lastRequest(t, llm)
	require.Len(t, req.UserTexts, 2)
	assert.Contains(t, req.UserTexts[0], "incomplete review")
	assert.Contains(t, req.UserTexts[0], reply)
	assert.Equal(t, "check the reviewer", req.UserTexts[1])
	assert.Len(t, llm.Requests(), 2)
}

func TestReviewCommandEffort(t *testing.T) {
	t.Parallel()
	llm := fakellm.New(t)
	e, env := modelEnv(t, llm)
	config := filepath.Join(e.StateDir, "..", "home", "config.toml")
	for _, c := range []struct{ model, effort, want string }{
		{"gpt-5.5", "ultra", "medium"},
		{"gpt-5.5", "high", "high"},
		{"private-reviewer", "ultra", "ultra"},
	} {
		writeFile(t, config, "review_model = \""+c.model+"\"\n")
		llm.Script(fakellm.Reply{Text: reviewClean})
		res := uahWith(t, env, "", "review", "-C", e.Workspace, "-e", c.effort, "--json", "review style")
		require.Equal(t, 0, res.code, res.stderr)
		var doc checkedReview
		require.NoError(t, json.Unmarshal([]byte(res.stdout), &doc))
		assert.Equal(t, c.want, doc.Effort)
		req := lastRequest(t, llm)
		assert.Equal(t, c.model, req.Model)
		assert.Equal(t, c.want, req.Effort)
	}
}
