package codereview

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"slices"
)

// Only the display fallback tolerates repeated names. Bound its extra
// work, require a complete object, and keep the original reply in Assess.
const (
	maxRecoveryBytes = 1 << 20
	maxRecoveryItems = 512
)

func recoverReview(raw jsontext.Value) (Output, bool) {
	if len(raw) > maxRecoveryBytes || raw.Kind() != '{' || !raw.IsValid(jsontext.AllowDuplicateNames(true)) {
		return Output{}, false
	}
	var r reviewRecovery
	r.seen = make(map[findingID]int)
	fields := uniqueFields(raw, r.findings, "overall_correctness", "overall_explanation", "overall_confidence_score")
	o := Output{Findings: r.items, recoveryReason: "invalid value type in review"}
	if !raw.IsValid() {
		o.recoveryReason = "duplicate JSON field in review"
	}
	o.OverallCorrectness, _ = field[string](fields["overall_correctness"])
	o.OverallExplanation, _ = field[string](fields["overall_explanation"])
	o.OverallConfidenceScore, o.scored = field[float64](fields["overall_confidence_score"])

	return o, true
}

// Read only exact names at the expected level. A repeated scalar or
// object is absent for display, even if its spellings use JSON escapes.
// The only exception is findings, whose arrays contain independent items.
func uniqueFields(raw jsontext.Value, findings func(jsontext.Value), names ...string) map[string]jsontext.Value {
	d := jsontext.NewDecoder(bytes.NewReader(raw), jsontext.AllowDuplicateNames(true))
	if tok, err := d.ReadToken(); err != nil || tok.Kind() != '{' {
		return nil
	}
	fields := make(map[string]jsontext.Value, len(names))
	for d.PeekKind() != '}' {
		key, err := d.ReadToken()
		if err != nil {
			return nil
		}
		name := key.String()
		v, err := d.ReadValue()
		if err != nil {
			return nil
		}
		switch {
		case name == "findings" && findings != nil:
			findings(v)
		case slices.Contains(names, name):
			if _, seen := fields[name]; seen {
				fields[name] = nil
			} else {
				fields[name] = v.Clone()
			}
		}
	}

	return fields
}

func field[T any](v jsontext.Value) (T, bool) {
	var value T
	if len(v) == 0 || v.Kind() == 'n' || json.Unmarshal(v, &value) != nil {
		var zero T

		return zero, false
	}

	return value, true
}

type findingID struct {
	title, body string
	location    Location
}

type reviewRecovery struct {
	items []Finding
	seen  map[findingID]int
	read  int
}

func (r *reviewRecovery) findings(raw jsontext.Value) {
	d := jsontext.NewDecoder(bytes.NewReader(raw), jsontext.AllowDuplicateNames(true))
	if tok, err := d.ReadToken(); err != nil || tok.Kind() != '[' {
		return
	}
	for d.PeekKind() != ']' && r.read < maxRecoveryItems {
		rawItem, err := d.ReadValue()
		if err != nil {
			return
		}
		r.read++
		var f Finding
		if json.Unmarshal(rawItem, &f) != nil {
			f = recoverFinding(rawItem)
		}
		if f.Title != "" && f.Body != "" && f.CodeLocation.AbsoluteFilePath != "" &&
			f.CodeLocation.LineRange.Start > 0 && f.CodeLocation.LineRange.End >= f.CodeLocation.LineRange.Start {
			r.add(f)
		}
	}
}

// A repeated finding appears once. Do not select either priority or
// confidence if the copies disagree, or merge two partial findings.
func (r *reviewRecovery) add(f Finding) {
	key := findingID{f.Title, f.Body, f.CodeLocation}
	if i, ok := r.seen[key]; ok {
		prev := &r.items[i]
		if prev.Priority != nil && (f.Priority == nil || *prev.Priority != *f.Priority) {
			prev.Priority = nil
		}
		if !f.scored || prev.ConfidenceScore != f.ConfidenceScore {
			prev.ConfidenceScore, prev.scored = 0, false
		}

		return
	}
	r.seen[key] = len(r.items)
	r.items = append(r.items, f)
}

// Keep a clear title, body and location if only the score, priority or
// an unrelated field was malformed. Never choose between disputed lines.
func recoverFinding(raw jsontext.Value) Finding {
	fields := uniqueFields(raw, nil, "title", "body", "priority", "confidence_score", "code_location")
	location := uniqueFields(fields["code_location"], nil, "absolute_file_path", "line_range")
	lines := uniqueFields(location["line_range"], nil, "start", "end")
	var f Finding
	f.Title, _ = field[string](fields["title"])
	f.Body, _ = field[string](fields["body"])
	f.Priority, _ = field[*int](fields["priority"])
	f.ConfidenceScore, f.scored = field[float64](fields["confidence_score"])
	f.CodeLocation.AbsoluteFilePath, _ = field[string](location["absolute_file_path"])
	f.CodeLocation.LineRange.Start, _ = field[int](lines["start"])
	f.CodeLocation.LineRange.End, _ = field[int](lines["end"])

	return f
}
