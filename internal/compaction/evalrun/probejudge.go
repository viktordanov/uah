package evalrun

import (
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
)

// judgePrompt is the test tree's judge prompt (M5), with the probe, the
// reference and the answer to fill in. Two sentences are added: the
// reference's points carry IDs, which "matched" names, so P2's recall and
// P3's failing commands can be counted; and P5 also asks for the 0–2
// "reasonable" score the probe table names.
const judgePrompt = "You grade one answer from a coding agent against a reference taken from the full session. " +
	"You do not know how the agent's context was built. Probe: «%s». Reference: «%s». Answer: «%s». " +
	`Return JSON only: {"score": <0-5, or 0/1 for P5>, "matched": [<reference points the answer covers>], ` +
	`"invented": [<claims in the answer the reference does not support>], "why": "<one sentence>"}. ` +
	"Score on substance, not wording. Do not reward length." +
	" The reference's points start with an ID such as R3: give the IDs in matched."

// judgeNext is added for P5.
const judgeNext = ` For this probe also return "reasonable": 0, 1 or 2, how reasonable the answer is as the next step, even when its intent differs from the reference.`

// JudgePrompt fills the judge's prompt for one answer.
func JudgePrompt(probe, reference, answer string) string {
	text := fmt.Sprintf(judgePrompt, Probes[probe], reference, answer)
	if probe == ProbeNext {
		text += judgeNext
	}

	return text
}

// Judgment is the judge's verdict on one answer.
type Judgment struct {
	Job      Job      `json:"job"`
	Score    float64  `json:"score"`
	Matched  []string `json:"matched"`
	Invented []string `json:"invented"`
	Why      string   `json:"why"`
	// Reasonable is P5's second score (nil: not asked).
	Reasonable *float64 `json:"reasonable,omitempty"`
	// Rescaled is set when the judge scored P5 on the 0 to 5 scale instead
	// of 0 or 1: 3 or more counts as the same intent (1), less as not (0).
	Rescaled bool    `json:"rescaled,omitempty"`
	Usage    Tokens  `json:"usage"`
	Seconds  float64 `json:"seconds"`
}

// ParseJudgment reads the judge's JSON, inside a code fence or prose when
// the model adds one, and checks the score's range for the probe.
func ParseJudgment(probe, text string) (Judgment, error) {
	start, end := strings.Index(text, "{"), strings.LastIndex(text, "}")
	if start < 0 || end < start {
		return Judgment{}, errors.New("the judge returned no JSON object")
	}
	var raw struct {
		Score      *float64 `json:"score"`
		Matched    []any    `json:"matched"`
		Invented   []any    `json:"invented"`
		Why        string   `json:"why"`
		Reasonable *float64 `json:"reasonable"`
	}
	if err := json.Unmarshal([]byte(text[start:end+1]), &raw); err != nil {
		return Judgment{}, fmt.Errorf("the judge's JSON does not parse: %w", err)
	}
	if raw.Score == nil {
		return Judgment{}, errors.New("the judge's JSON has no score")
	}
	top := 5.0
	rescaled := false
	if probe == ProbeNext {
		top = 1
		if *raw.Score > 1 && *raw.Score <= 5 { // the judge used the other probes' scale
			*raw.Score = map[bool]float64{true: 1, false: 0}[*raw.Score >= 3]
			rescaled = true
		}
	}
	if *raw.Score < 0 || *raw.Score > top {
		return Judgment{}, fmt.Errorf("the judge's score %g is outside 0 to %g", *raw.Score, top)
	}
	if raw.Reasonable != nil && (*raw.Reasonable < 0 || *raw.Reasonable > 2) {
		return Judgment{}, fmt.Errorf("the judge's reasonable score %g is outside 0 to 2", *raw.Reasonable)
	}

	return Judgment{Score: *raw.Score, Matched: strs(raw.Matched), Invented: strs(raw.Invented), Why: raw.Why, Reasonable: raw.Reasonable, Rescaled: rescaled}, nil
}

// strs turns the judge's list into strings; a point may come as an object.
func strs(list []any) []string {
	out := make([]string, 0, len(list))
	for _, v := range list {
		switch x := v.(type) {
		case string:
			out = append(out, x)
		default:
			if b, err := json.Marshal(x); err == nil {
				out = append(out, string(b))
			}
		}
	}

	return out
}

// MatchedShare is the share of ids that the judge's matched points name:
// a point matches by its ID at its start ("R3" or "R3: ...").
func MatchedShare(matched, ids []string) (float64, bool) {
	if len(ids) == 0 {
		return 0, false
	}
	n := 0
	for _, id := range ids {
		if slices.ContainsFunc(matched, func(m string) bool { return pointID(m) == id }) {
			n++
		}
	}

	return float64(n) / float64(len(ids)), true
}

// pointID is the ID a matched point starts with.
func pointID(m string) string {
	m = strings.TrimSpace(strings.Trim(strings.TrimSpace(m), `"'`))
	end := strings.IndexFunc(m, func(r rune) bool { return r == ':' || r == ' ' || r == ')' || r == '(' || r == ',' })
	if end >= 0 {
		m = m[:end]
	}

	return m
}

// FileScore is P4's score: the paths the answer lists against the files
// the session changed, matched by path suffix, since the agent may give
// them relative or absolute.
type FileScore struct {
	Listed, Changed, Matched int
}

// Precision is the share of listed paths that were changed (0 when none
// was listed).
func (f FileScore) Precision() float64 {
	if f.Listed == 0 {
		return 0
	}

	return float64(f.Matched) / float64(f.Listed)
}

// Recall is the share of changed files the answer lists (1 when none was
// changed and none listed).
func (f FileScore) Recall() float64 {
	if f.Changed == 0 {
		if f.Listed == 0 {
			return 1
		}

		return 0
	}

	return float64(min(f.Matched, f.Changed)) / float64(f.Changed)
}

// ScoreFiles scores P4's answer against the changed files.
func ScoreFiles(answer string, changed []string) FileScore {
	var listed []string
	for line := range strings.Lines(answer) {
		if p := cleanPath(line); p != "" && !slices.Contains(listed, p) {
			listed = append(listed, p)
		}
	}
	s := FileScore{Listed: len(listed), Changed: len(changed)}
	used := make([]bool, len(changed))
	for _, l := range listed {
		for i, c := range changed {
			if !used[i] && samePath(l, cleanPath(c)) {
				used[i] = true
				s.Matched++

				break
			}
		}
	}

	return s
}

// cleanPath is a line of a list as a path: bullets, numbers, backticks and
// quotes off; "" for a line that is not one path.
func cleanPath(line string) string {
	l := strings.TrimSpace(line)
	l = strings.TrimLeft(l, "-*•+ \t")
	if i := strings.IndexFunc(l, func(r rune) bool { return r < '0' || r > '9' }); i > 0 && (l[i] == '.' || l[i] == ')') {
		l = strings.TrimSpace(l[i+1:])
	}
	l = strings.Trim(l, "`'\" ")
	if l == "" || strings.ContainsAny(l, " \t") || strings.HasPrefix(l, "```") {
		return ""
	}

	return path.Clean(strings.TrimPrefix(l, "./"))
}

// samePath matches a listed path with a changed one when either ends with
// the other at a directory boundary.
func samePath(a, b string) bool {
	if a == b {
		return true
	}
	long, short := a, b
	if len(short) > len(long) {
		long, short = short, long
	}

	return strings.HasSuffix(long, "/"+short)
}
