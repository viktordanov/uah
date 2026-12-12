package codereview

import (
	"context"
	"encoding/json/jsontext"
	"fmt"
	"path/filepath"
	"strings"
)

// Validity is independent of whether the reviewer answered and of its
// verdict. Valid confirms the output contract and location checks only.
type Validity string

const (
	Valid       Validity = "valid"
	Incomplete  Validity = "incomplete"
	Unverified  Validity = "unverified"
	Unavailable Validity = "unavailable"
)

// Assess keeps the first answer, including prose and invalid findings.
// An extracted object can be displayed but cannot turn surrounding
// warnings or malformed output into a clean result.
func (s Scope) Assess(ctx context.Context, text string) Output {
	out := Parse(text)
	out.RawResponse = text
	out.Validity, out.ValidityReason = s.assess(ctx, out)
	return out
}

func (s Scope) assess(ctx context.Context, o Output) (Validity, string) {
	if o.recoveryReason != "" {
		return Incomplete, o.recoveryReason
	}
	raw := jsontext.Value(o.RawResponse)
	if raw.Kind() != '{' || !raw.IsValid() {
		return Incomplete, "expected a single JSON review object"
	}
	if reason := o.missing(); reason != "" {
		return Incomplete, reason
	}
	if !o.scored || o.OverallConfidenceScore < 0 || o.OverallConfidenceScore > 1 {
		return Incomplete, "expected overall_confidence_score from 0 to 1"
	}
	for i, f := range o.Findings {
		if !f.scored || f.ConfidenceScore < 0 || f.ConfidenceScore > 1 {
			return Incomplete, fmt.Sprintf("finding %d needs confidence_score from 0 to 1", i+1)
		}
	}
	if s.changes != nil && s.problem == "" {
		if !s.changes.Unchanged(ctx) {
			return Unverified, "the Git scope changed or could not be rechecked"
		}
		for i, f := range o.Findings {
			loc := f.CodeLocation
			if !s.changes.Overlaps(loc.AbsoluteFilePath, loc.LineRange.Start, loc.LineRange.End) {
				return Incomplete, fmt.Sprintf("finding %d does not overlap the mapped changes", i+1)
			}
		}
	}
	if s.problem != "" {
		return Unverified, s.problem
	}
	if s.changes == nil {
		return Unverified, "no fixed Git scope"
	}

	return Valid, ""
}

func (o Output) missing() string {
	switch {
	case o.unexpected:
		return "unexpected review field or incorrect capitalization"
	case o.Findings == nil:
		return "missing findings array"
	case o.OverallCorrectness != VerdictCorrect && o.OverallCorrectness != VerdictIncorrect:
		return "missing or invalid overall_correctness verdict"
	case strings.TrimSpace(Clean(o.OverallExplanation)) == "":
		return "missing overall_explanation"
	}
	for i, f := range o.Findings {
		loc := f.CodeLocation
		switch {
		case f.unexpected:
			return fmt.Sprintf("finding %d has an unexpected field or incorrect capitalization", i+1)
		case strings.TrimSpace(Clean(f.Heading())) == "" || strings.TrimSpace(Clean(f.Body)) == "":
			return fmt.Sprintf("finding %d needs a title and body", i+1)
		case f.Priority != nil && (*f.Priority < 0 || *f.Priority > 3):
			return fmt.Sprintf("finding %d has an invalid priority", i+1)
		case !filepath.IsAbs(loc.AbsoluteFilePath) || loc.LineRange.Start < 1 || loc.LineRange.End < loc.LineRange.Start:
			return fmt.Sprintf("finding %d needs an absolute path and valid lines", i+1)
		}
	}

	return ""
}

// Warning is part of every human-readable handoff of an answer that
// cannot establish a clean review. No raw model output enters the label.
func (o Output) Warning() string {
	if o.Validity != Incomplete && o.Validity != Unverified {
		return ""
	}
	return string(o.Validity) + " review: " + o.ValidityReason
}

// Headline keeps an empty findings array from reading as a clean review.
func (o Output) Headline() string {
	if o.Warning() == "" {
		return o.Counts()
	}
	text := string(o.Validity) + " review"
	if len(o.Findings) > 0 {
		text += " · " + o.Counts()
	}

	return text
}
