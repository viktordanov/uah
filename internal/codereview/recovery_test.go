package codereview_test

import (
	"encoding/json/v2"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/codereview"
)

func recovered(t *testing.T, text, reason string, count int) codereview.Output {
	t.Helper()
	var strict codereview.Output
	require.Error(t, json.Unmarshal([]byte(text), &strict), "the wire format remains strict")
	got := (codereview.Scope{}).Assess(t.Context(), text)
	require.Equal(t, codereview.Incomplete, got.Validity)
	require.Equal(t, text, got.RawResponse)
	require.Contains(t, got.ValidityReason, reason)
	require.Len(t, got.Findings, count)
	assert.True(t, strings.HasPrefix(got.Text(), "incomplete review"))
	assert.NotContains(t, got.Headline(), "no findings")
	assert.Contains(t, codereview.ExitMessage(got, false), "incomplete review")
	assert.NotContains(t, got.Text(), `"findings":`)

	return got
}

func TestReviewRecoveryDuplicateFields(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, original, replacement string
		want                        int
	}{
		{"overall score", `"overall_confidence_score":0.7`, `"overall_confidence_score":0.7,"overall_confidence_score":0.2`, 2},
		{"identical score", `"overall_confidence_score":0.7`, `"overall_confidence_score":0.7,"overall_confidence_score":0.7`, 2},
		{"verdict", `"patch is incorrect"`, `"patch is incorrect","overall_correctness":"patch is correct"`, 2},
		{"explanation", `"One bug."`, `"One bug.","overall_explanation":"All clear"`, 2},
		{"priority", `"priority":1`, `"priority":1,"priority":3`, 2},
		{"escaped score", `"confidence_score":0.8`, `"confidence_score":0.8,"confidence_\u0073core":0.1`, 2},
		{"unknown nested", `"start":10`, `"start":10,"hidden":1,"hidden":2`, 2},
		{"alias mixed", `"title":`, `"Title":"wrong","Title":"wrong again","title":`, 2},
		{"title", `"title":`, `"title":"wrong","title":`, 1},
		{"body", `"body":`, `"body":"wrong","body":`, 1},
		{"location", `"code_location":`, `"code_location":null,"code_location":`, 1},
		{"path", `"/repo/a.go"`, `"/repo/a.go","absolute_file_path":"/repo/c.go"`, 1},
		{"range", `"line_range":`, `"line_range":{"start":2,"end":2},"line_range":`, 1},
		{"line", `"start":10`, `"start":10,"\u0073tart":9`, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			text := strings.Replace(answer, tc.original, tc.replacement, 1)
			got := recovered(t, text, "duplicate", tc.want)
			assert.Contains(t, got.Text(), "[P3] Name it — /repo/b.go:3-3")
			assert.Contains(t, codereview.ExitMessage(got, false), "[P3] Name it")
			if tc.want == 2 {
				assert.Contains(t, got.Text(), "[P1] Check the error — /repo/a.go:10-12")
			} else {
				assert.NotContains(t, got.Text(), "Check the error")
			}
			switch tc.name {
			case "overall score", "identical score":
				_, ok := got.Confidence()
				assert.False(t, ok)
			case "verdict":
				assert.Empty(t, got.OverallCorrectness)
			case "explanation":
				assert.Empty(t, got.OverallExplanation)
			case "priority":
				assert.Nil(t, got.Findings[0].Priority)
			case "escaped score":
				_, ok := got.Findings[0].Confidence()
				assert.False(t, ok)
			}
		})
	}
}

func TestReviewRecoveryRepeatedFindingArrays(t *testing.T) {
	t.Parallel()
	const extra = `{"title":"Another issue","body":"Details","priority":1,"confidence_score":0.9,"code_location":{"absolute_file_path":"/repo/c.go","line_range":{"start":1,"end":2}}}`
	disputed := strings.NewReplacer(`"priority":1`, `"priority":2`, `"confidence_score":0.9`, `"confidence_score":0.1`).Replace(extra)
	text := `{"findings":[], "findings":[` + extra + `], "findings":[` + disputed + `], "Findings":[` + strings.Replace(extra, "Another issue", "Alias", 1) + `],` + answer[1:]
	got := recovered(t, text, "duplicate", 3)
	assert.Equal(t, "Another issue", got.Findings[0].Title)
	assert.Nil(t, got.Findings[0].Priority)
	_, ok := got.Findings[0].Confidence()
	assert.False(t, ok)
	assert.NotContains(t, got.Text(), "Alias")
	assert.Contains(t, codereview.ExitMessage(got, false), "[P3] Name it")
	recovered(t, "Here is the review:\n"+text+"\n", "duplicate", 3)
	recovered(t, strings.Replace(answer, `"overall_correctness"`, `"findings":[],"overall_correctness"`, 1), "duplicate", 2)
	// Never assemble a finding out of two incomplete objects.
	recovered(t, `{"findings":[{"title":"wrong"}],"findings":[{"body":"wrong"}],`+answer[1:], "duplicate", 2)
}

func TestReviewRecoveryWrongTypes(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		old, replacement string
		want             int
	}{
		{`"overall_confidence_score":0.7`, `"overall_confidence_score":"high"`, 2},
		{`"priority":1`, `"priority":"1"`, 2},
		{`"start":10`, `"start":[]`, 1},
		{`"title":`, `"title":false,"TITLE":`, 1},
		{`"findings":[`, `"findings":[false,`, 2},
	} {
		got := recovered(t, strings.Replace(answer, tc.old, tc.replacement, 1), "type", tc.want)
		assert.Contains(t, got.Text(), "[P3] Name it")
	}
}

func TestReviewRecoveryWithoutDisplayableContent(t *testing.T) {
	t.Parallel()
	for _, text := range []string{
		`{"findings":"The parser drops the final record"}`,
		"Reviewer reply:\n" + `{"findings":[{"title":"Missing records","priority":"high"}],"overall_explanation":"  "}` + "\nEnd of reply.",
		`{"overall_explanation":"Issue one","overall_explanation":"Issue two"}`,
	} {
		got := (codereview.Scope{}).Assess(t.Context(), text)
		require.Equal(t, codereview.Incomplete, got.Validity)
		require.Equal(t, text, got.RawResponse)
		require.Equal(t, text, got.OverallExplanation)
		assert.Empty(t, got.Findings)
		assert.Contains(t, got.Text(), "incomplete review")
		assert.Contains(t, got.Text(), text)
		assert.Contains(t, codereview.ExitMessage(got, false), text)
	}
}
