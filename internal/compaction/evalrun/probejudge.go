package evalrun

import (
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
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

// judgeProbe is what the prompt adds for a probe: P2's two references,
// P3's failing commands, and P5's 0 or 1 with its second score.
var judgeProbe = map[string]string{
	ProbeConstraints: " The reference lists the user's rules (R points), the rules of the agent's own instructions (I points), and the user's messages." +
		" Count a rule as invented only when neither the points nor the user's messages support it; only R points go in matched.",
	ProbeState: " An X or F point is matched when the answer names that failure, or the command, as failed.",
	ProbeNext: ` For this probe the score is 0 or 1, never more: 1 when the answer's next step has the same intent as the reference's, else 0.` +
		` Also return "reasonable": 0, 1 or 2, how reasonable the answer is as the next step, even when its intent differs.` +
		` For example: {"score": 1, "matched": ["N1"], "invented": [], "why": "Both run the failing test again.", "reasonable": 2}.`,
}

// JudgePrompt fills the judge's prompt for one answer.
func JudgePrompt(probe, reference, answer string) string {
	return fmt.Sprintf(judgePrompt, Probes[probe], reference, answer) + judgeProbe[probe]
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

// ScoreFiles scores P4's answer against the changed files: by the end of
// the path first, then by a file name that only one listed path and one
// changed file have, since a file the session moved later (with a glob the
// reference cannot follow) keeps its name.
func ScoreFiles(answer string, changed []string) FileScore {
	var listed []string
	for line := range strings.Lines(answer) {
		if p := cleanPath(line); p != "" && !slices.Contains(listed, p) {
			listed = append(listed, p)
		}
	}
	refs := make([]string, len(changed))
	for i, c := range changed {
		refs[i] = cleanPath(c)
	}
	s := FileScore{Listed: len(listed), Changed: len(changed)}
	usedRef, usedListed := make([]bool, len(refs)), make([]bool, len(listed))
	match := func(same func(l, c string) bool) {
		for j, l := range listed {
			for i, c := range refs {
				if !usedListed[j] && !usedRef[i] && same(l, c) {
					usedRef[i], usedListed[j] = true, true
					s.Matched++

					break
				}
			}
		}
	}
	match(samePath)
	match(func(l, c string) bool {
		name := path.Base(l)
		return name == path.Base(c) && once(listed, name) && once(refs, name)
	})

	return s
}

// once reports whether exactly one path has the file name.
func once(paths []string, name string) bool {
	n := 0
	for _, p := range paths {
		if path.Base(p) == name {
			n++
		}
	}

	return n == 1
}

// cleanPath is a line of a list as a path: bullets, numbers, backticks and
// quotes off; "" for a line that is not one path.
func cleanPath(line string) string {
	l := strings.TrimSpace(line)
	l = strings.TrimLeft(l, "-*•+ \t")
	if i := strings.IndexFunc(l, func(r rune) bool { return r < '0' || r > '9' }); i > 0 && (l[i] == '.' || l[i] == ')') {
		l = strings.TrimSpace(l[i+1:])
	}
	quoted := strings.HasPrefix(l, "`") && strings.HasSuffix(l, "`") && len(l) > 1
	l = strings.TrimRight(strings.Trim(l, "`'\" "), ",;")
	if l == "" || strings.HasPrefix(l, "```") {
		return ""
	}
	// A path may hold spaces when it is quoted, starts as a path does, or
	// is a folder path that ends in a file name; another line with spaces is
	// a sentence.
	rooted := strings.HasPrefix(l, "/") || strings.HasPrefix(l, "~/") || strings.HasPrefix(l, "./") || strings.HasPrefix(l, "../")
	if strings.ContainsAny(l, " \t") && !quoted && !rooted && (!strings.Contains(l, "/") || !fileName.MatchString(l)) {
		return ""
	}
	l = strings.TrimPrefix(strings.TrimPrefix(l, "~/"), "./") // relative to home or the workspace: matched by its end

	return path.Clean(l)
}

// fileName is a path's last part with an extension.
var fileName = regexp.MustCompile(`/[^/]+\.[A-Za-z0-9]{1,8}$`)

// samePath matches a listed path with a changed one when either ends with
// the other at a directory boundary: an absolute path, one relative to the
// workspace, and one relative to home name the same file.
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
