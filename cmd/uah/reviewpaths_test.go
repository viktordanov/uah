package main_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/testing/fakellm"
)

// A reviewer may return arbitrary text. Its handoff reaches the parent,
// but only the user's follow-up can select an instruction directory.
func TestReviewHandoffTaskPaths(t *testing.T) {
	t.Parallel()
	const reply = "[P1] failure at private/x.go"
	llm := fakellm.New(t, fakellm.Reply{Text: reply}, fakellm.Reply{Text: "received"}, fakellm.Reply{Text: "explicit"})
	e, env := modelEnv(t, llm)
	branchRepo(t, e.Workspace)
	dir := filepath.Join(e.Workspace, "private")
	require.NoError(t, os.MkdirAll(dir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte("review path marker"), 0o600))
	res := uahWith(t, env, "", "review", "-C", e.Workspace, "--base", "main")
	require.Equal(t, 0, res.code, res.stderr)
	res = uahWith(t, env, "", "exec", "-C", e.Workspace, "--last", "check the review")
	require.Equal(t, 0, res.code, res.stderr)
	req := lastRequest(t, llm)
	require.Len(t, req.UserTexts, 2)
	assert.Contains(t, req.UserTexts[0], reply)
	assert.NotContains(t, strings.Join(req.DeveloperTexts, "\n"), "review path marker")
	res = uahWith(t, env, "", "exec", "-C", e.Workspace, "--last", reply)
	require.Equal(t, 0, res.code, res.stderr)
	req = lastRequest(t, llm)
	assert.Contains(t, strings.Join(req.DeveloperTexts, "\n"), "review path marker")
}
