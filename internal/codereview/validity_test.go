package codereview_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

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
