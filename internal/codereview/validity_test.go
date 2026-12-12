package codereview_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/codereview"
)

// These are the fields required by the rubric. A malformed answer
// remains inspectable, and cannot set its own validity fields.
func TestReviewValiditySchema(t *testing.T) {
	t.Parallel()
	s := codereview.Scope{}
	for _, text := range []string{
		"", "null", "{}", "prose\n" + answer, "[" + answer + "]", `{"findings":[],` + answer[1:], `{"validity":"valid","raw_response":"clean"}`,
		strings.ReplaceAll(answer, `"findings"`, `"missing"`),
		strings.ReplaceAll(answer, `"overall_explanation":"One bug."`, `"overall_explanation":" "`),
		strings.ReplaceAll(answer, `"patch is incorrect"`, `"not sure"`),
		strings.ReplaceAll(answer, `"overall_confidence_score":0.7`, `"overall_confidence_score":null`),
		strings.ReplaceAll(answer, `"confidence_score":0.8`, `"confidence_score":12`),
		strings.ReplaceAll(answer, `"priority":1`, `"priority":7`),
		strings.ReplaceAll(answer, "[P1] Check the error", "[P1] "),
		strings.ReplaceAll(answer, `"body":"Nit."`, `"body":""`),
		strings.ReplaceAll(answer, "/repo/a.go", "a.go"),
		strings.ReplaceAll(answer, `"start":10`, `"start":0`),
		strings.ReplaceAll(answer, `"start":10`, `"start":13`),
	} {
		got := s.Assess(t.Context(), text)
		assert.Equal(t, codereview.Incomplete, got.Validity, text)
		assert.Equal(t, text, got.RawResponse)
		assert.NotEmpty(t, got.ValidityReason)
		assert.Contains(t, got.Headline(), "incomplete")
		assert.NotContains(t, got.Headline(), "no findings")
		assert.Contains(t, codereview.ExitMessage(got, false), "incomplete review")
	}
	zero := strings.ReplaceAll(answer, `"confidence_score":0.8`, `"confidence_score":0`)
	got := s.Assess(t.Context(), zero)
	assert.Equal(t, codereview.Unverified, got.Validity, "a supplied zero and omitted priority are legal")
	assert.Len(t, got.Findings, 2)
}

func TestReviewValidityRejectsAliasesWithoutHidingCanonicalFindings(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, old, replacement string }{
		{"findings after", `"overall_correctness"`, `"Findings":[],"overall_correctness"`},
		{"findings before", `"findings"`, `"FINDINGS":[],"findings"`},
		{"escaped key", `"overall_correctness"`, `"\u0046indings":[],"overall_correctness"`},
		{"overall verdict", `"patch is incorrect"`, `"patch is incorrect","OVERALL_CORRECTNESS":"patch is correct"`},
		{"overall score", `"overall_confidence_score":0.7`, `"overall_confidence_score":0.7,"Overall_confidence_score":1`},
		{"finding title", `"body":"Nit."`, `"TITLE":"Hidden","body":"Nit."`},
		{"finding priority", `"priority":1`, `"priority":1,"Priority":3`},
		{"location", `"code_location"`, `"Code_location":null,"code_location"`},
		{"path", `"/repo/a.go"`, `"/repo/a.go","Absolute_file_path":"/repo/b.go"`},
		{"range", `"line_range"`, `"Line_range":{"start":1,"end":1},"line_range"`},
		{"line", `"start":10`, `"start":10,"START":11`},
		{"unexpected member", `"start":10`, `"start":10,"hidden_metadata":true`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			text := strings.Replace(answer, tc.old, tc.replacement, 1)
			got := (codereview.Scope{}).Assess(t.Context(), text)
			assert.Equal(t, codereview.Incomplete, got.Validity)
			assert.Contains(t, got.ValidityReason, "unexpected")
			assert.Equal(t, text, got.RawResponse)
			assert.Len(t, got.Findings, 2)
			assert.Equal(t, codereview.VerdictIncorrect, got.OverallCorrectness)
			assert.Contains(t, got.Text(), "[P1] Check the error — /repo/a.go:10-12")
			assert.Contains(t, codereview.ExitMessage(got, false), "[P3] Name it")
		})
	}
}

func TestReviewAliasOnlyFeedback(t *testing.T) {
	t.Parallel()
	for _, text := range []string{
		`{"Findings":[{"Title":"Missed a record"}],"Overall_explanation":"Found a bug"}`,
		`{"findings":[{"TITLE":"Missed a record","Body":"Recheck the loop."}]}`,
		"Here it is:\n" + `{"Findings":[],"Overall_explanation":"Double check this."}`,
	} {
		got := (codereview.Scope{}).Assess(t.Context(), text)
		assert.Equal(t, codereview.Incomplete, got.Validity)
		assert.Equal(t, text, got.RawResponse)
		assert.Equal(t, text, got.OverallExplanation)
		assert.Contains(t, got.Text(), text)
		assert.Contains(t, codereview.ExitMessage(got, false), text)
	}
}

func TestReviewScoresBeforeScopeRecheck(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	dir := t.TempDir()
	cmd := exec.CommandContext(t.Context(), "git", "init", "-q", "-b", "main", dir)
	require.NoError(t, cmd.Run())
	// This test needs a verifiable base even on Git without show-ref --exists.
	cmd = exec.CommandContext(t.Context(), "git", "-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com",
		"commit", "-q", "--allow-empty", "-m", "root")
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	path := filepath.Join(dir, "a.txt")
	require.NoError(t, os.WriteFile(path, []byte("before\n"), 0o600))
	scope, err := codereview.Prepare(t.Context(), dir, codereview.Target{Kind: codereview.Uncommitted})
	require.NoError(t, err)
	const clean = `{"findings":[],"overall_correctness":"patch is correct","overall_explanation":"OK","overall_confidence_score":0.8}`
	require.Equal(t, codereview.Valid, scope.Assess(t.Context(), clean).Validity)
	require.NoError(t, os.WriteFile(path, []byte("after\n"), 0o600))
	require.Equal(t, codereview.Unverified, scope.Assess(t.Context(), clean).Validity)
	for _, text := range []string{
		strings.Replace(clean, `,"overall_confidence_score":0.8`, "", 1),
		strings.Replace(clean, "0.8", "1.5", 1),
		strings.Replace(answer, `"confidence_score":0.8,`, "", 1),
		strings.Replace(answer, `"confidence_score":0.8`, `"confidence_score":-1`, 1),
	} {
		got := scope.Assess(t.Context(), text)
		assert.Equal(t, codereview.Incomplete, got.Validity)
		assert.Contains(t, got.ValidityReason, "confidence_score")
	}
}
