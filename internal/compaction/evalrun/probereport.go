package evalrun

import (
	"fmt"
	"io"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// WriteV1 prints V1's results: numbers and item types only.
func WriteV1(w io.Writer, res []V1Result) {
	ok := 0
	for _, v := range res {
		if v.OK() {
			ok++
		}
	}
	fmt.Fprintf(w, "V1: %d of %d probe runs sent the expected request\n\n", ok, len(res))
	fmt.Fprintln(w, "| cut | ok | requests | compactions | items sent | items expected | updates sent | updates expected | first mismatch | instructions (bytes sent / expected) | model, effort→effective, tools | note |")
	fmt.Fprintln(w, "| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |")
	for _, v := range res {
		mismatch := "–"
		if v.Mismatch >= 0 {
			mismatch = fmt.Sprintf("%d: %s", v.Mismatch, v.MismatchWhat)
		}
		note := v.Error
		instr := "same"
		if !v.SameInstructions {
			instr = fmt.Sprintf("%d / %d", v.SentInstructions, v.ExpectedInstructions)
		}
		fmt.Fprintf(w, "| %s | %s | %d | %d | %d | %d | %d | %d | %s | %s | %s %s→%s %s, %d | %s |\n", v.Cut, yes(v.OK()), v.Requests, v.Compactions, v.Sent, v.Expected, v.SentUpdates, v.ExpectedUpdates, mismatch, instr, v.Model, v.Effort, v.Effective, v.Tier, v.Tools, note)
	}
}

func yes(b bool) string {
	if b {
		return "yes"
	}

	return "no"
}

// ProbeReport writes the run's numbers-only report to report.md in its
// folder and to w.
func ProbeReport(plan Plan, opts ProbeOptions, w io.Writer) error {
	r := &probeRun{plan: plan, opts: opts, dir: ProbeDir(opts.Lab, plan), budget: &budget{path: filepath.Join(ProbeDir(opts.Lab, plan), "calls.count"), max: plan.MaxCalls}}
	cuts, err := r.loadCuts()
	if err != nil {
		return err
	}
	var b strings.Builder
	r.writeReport(&b, cuts)
	if err := os.WriteFile(filepath.Join(r.dir, "report.md"), []byte(b.String()), 0o600); err != nil {
		return fmt.Errorf("failed to write the report: %w", err)
	}
	_, err = io.WriteString(w, b.String())

	return err
}

// cell is the scores of one strategy, cut and probe over the repeats.
type cell struct {
	scores, reasonable []float64
	recall, invented   []float64 // P2
	failing            []float64 // P3
	precision, filesR  []float64 // P4
}

func (r *probeRun) writeReport(w io.Writer, cuts []ProbeCut) {
	p := r.plan
	fmt.Fprintf(w, "# Probe run %s\n\n", p.Name)
	fmt.Fprintf(w, "Model %s, effort %s; %d repeats; model calls used %d of %d. Numbers only: answers, references and judgments stay in the lab.\n\n", p.Model, p.Effort, p.Repeats, r.budget.used(), p.MaxCalls)
	fmt.Fprintln(w, "## Cuts")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "| cut | model | round | raw history | request before the probe | method | skipped |")
	fmt.Fprintln(w, "| --- | --- | --- | --- | --- | --- | --- |")
	for _, c := range cuts {
		fmt.Fprintf(w, "| %s | %s | %d | %s | %s | %s | %s |\n", c.Name, dash(c.Model), c.Round, thousands(c.RawTokens), thousands(c.ViewTokens), dash(c.Method), dash(c.Skipped))
	}
	cells, calls, perCut := r.collect(cuts)
	at := func(cut, probe string) *cell {
		if x := cells[cut+"/"+probe]; x != nil {
			return x
		}

		return &cell{}
	}
	fmt.Fprintln(w)
	fmt.Fprintln(w, "## Scores")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Mean over the repeats, and the spread (highest − lowest) in brackets. P1 to P3 are the judge's 0–5, P5 its 0/1 (same intent); P4 is the recall of the changed files, which the reference takes from apply_patch calls and the file changes Bash commands show.")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "| cut | "+strings.Join(p.Probes, " | ")+" |")
	fmt.Fprintln(w, "| --- |"+strings.Repeat(" --- |", len(p.Probes)))
	for _, c := range cuts {
		if c.Skipped != "" {
			continue
		}
		row := []string{c.Name}
		for _, probe := range p.Probes {
			x := at(c.Name, probe)
			if probe == ProbeFiles {
				row = append(row, meanSpread(x.filesR, true))
			} else {
				row = append(row, meanSpread(x.scores, false))
			}
		}
		fmt.Fprintln(w, "| "+strings.Join(row, " | ")+" |")
	}
	fmt.Fprintln(w)
	fmt.Fprintln(w, "## Other measures")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "P4's precision is a lower bound: a file a script or program wrote is not in the reference, so listing it counts against the answer. P3's failures recalled are the share of the tail's failures (X points) the judge matched.")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "| cut | P2 rules recalled | P2 rules invented | P3 failures recalled (X) | P4 precision (at least) | P5 reasonable (0–2) |")
	fmt.Fprintln(w, "| --- | --- | --- | --- | --- | --- |")
	for _, c := range cuts {
		if c.Skipped != "" {
			continue
		}
		fmt.Fprintf(w, "| %s | %s | %s | %s | %s | %s |\n", c.Name,
			meanSpread(at(c.Name, ProbeConstraints).recall, true), meanSpread(at(c.Name, ProbeConstraints).invented, false),
			meanSpread(at(c.Name, ProbeState).failing, true), meanSpread(at(c.Name, ProbeFiles).precision, true),
			meanSpread(at(c.Name, ProbeNext).reasonable, false))
	}
	fmt.Fprintln(w)
	fmt.Fprintln(w, "## Calls")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "| kind | calls | valid | mean input | mean cached | mean output | mean seconds | input against expected |")
	fmt.Fprintln(w, "| --- | --- | --- | --- | --- | --- | --- | --- |")
	for _, k := range slices.Sorted(maps.Keys(calls)) {
		s := calls[k]
		fmt.Fprintf(w, "| %s | %d | %d | %s | %s | %s | %.0f | %s |\n", k, s.n, s.valid, thousands(int64(mean(s.input))), thousands(int64(mean(s.cached))), thousands(int64(mean(s.output))), mean(s.seconds), ratio(s.ratio))
	}
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Per cut: the reported input against the estimate of the expected request, and the input items the provider removed before the model read them (its input_transformations). A ratio far from the others is a record the engine set aside, or reasoning the provider removed.")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "| cut | runs | valid | mean input | input against expected | items the provider removed (mean) | changes by type, action and reason (mean per run) |")
	fmt.Fprintln(w, "| --- | --- | --- | --- | --- | --- | --- |")
	for _, c := range cuts {
		if s := perCut[c.Name]; s != nil {
			fmt.Fprintf(w, "| %s | %d | %d | %s | %s | %s | %s |\n", c.Name, s.n, s.valid, thousands(int64(mean(s.input))), ratio(s.ratio), meanSpread(s.removed, false), s.changeText())
		}
	}
	fmt.Fprintln(w)
	r.writeValidity(w, cells)
}

// callStats are one kind of call's numbers.
type callStats struct {
	n, valid                                       int
	input, cached, output, seconds, ratio, removed []float64
	// changes are the provider's input changes by "type action reason",
	// one count per valid run.
	changes map[string][]float64
}

// collect reads the answers and judgments into cells, and the calls'
// numbers by kind.
func (r *probeRun) collect(cuts []ProbeCut) (cells map[string]*cell, calls, perCut map[string]*callStats) {
	cells, calls, perCut = map[string]*cell{}, map[string]*callStats{}, map[string]*callStats{}
	stat := func(m map[string]*callStats, k string) *callStats {
		if m[k] == nil {
			m[k] = &callStats{}
		}

		return m[k]
	}
	byName := map[string]ProbeCut{}
	for _, c := range cuts {
		byName[c.Name] = c
	}
	for _, j := range r.plan.Jobs(cuts) {
		key := j.Cut + "/" + j.Probe
		if cells[key] == nil {
			cells[key] = &cell{}
		}
		x := cells[key]
		var a Answer
		if readJSON(r.answerFile(j), &a) != nil {
			continue
		}
		for _, s := range []*callStats{stat(calls, "probe "+j.Probe), stat(perCut, j.Cut)} {
			s.add(a)
		}
		if !a.Valid() {
			continue
		}
		var ref Reference
		refOK := readJSON(filepath.Join(r.opts.refs(), byName[j.Cut].Case()+".json"), &ref) == nil
		if j.Probe == ProbeFiles {
			if refOK {
				f := ScoreFiles(a.Text, ref.Changed)
				x.filesR, x.precision = append(x.filesR, f.Recall()), append(x.precision, f.Precision())
			}

			continue
		}
		var jd Judgment
		if readJSON(r.judgmentFile("judgments", j), &jd) != nil {
			continue
		}
		js := stat(calls, "judge")
		js.n++
		js.valid++
		js.input, js.cached, js.output, js.seconds = append(js.input, float64(jd.Usage.Input)), append(js.cached, float64(jd.Usage.Cached)), append(js.output, float64(jd.Usage.Output)), append(js.seconds, jd.Seconds)
		x.scores = append(x.scores, jd.Score)
		if jd.Reasonable != nil {
			x.reasonable = append(x.reasonable, *jd.Reasonable)
		}
		if refOK {
			_, ids := ref.Points(j.Probe)
			share, ok := MatchedShare(jd.Matched, ids)
			switch {
			case j.Probe == ProbeConstraints && ok:
				x.recall = append(x.recall, share)
			case j.Probe == ProbeState && ok:
				x.failing = append(x.failing, share)
			}
		}
		if j.Probe == ProbeConstraints {
			x.invented = append(x.invented, float64(len(jd.Invented)))
		}
	}

	return cells, calls, perCut
}

// add counts a probe run: its numbers when it is valid.
func (s *callStats) add(a Answer) {
	s.n++
	if !a.Valid() {
		return
	}
	s.valid++
	s.input, s.cached, s.output, s.seconds = append(s.input, float64(a.Usage.Input)), append(s.cached, float64(a.Usage.Cached)), append(s.output, float64(a.Usage.Output)), append(s.seconds, a.Seconds)
	if a.Expected > 0 {
		s.ratio = append(s.ratio, float64(a.Usage.Input)/float64(a.Expected))
	}
	s.removed = append(s.removed, float64(a.Removed()))
	if s.changes == nil {
		s.changes = map[string][]float64{}
	}
	counts := a.ChangeCounts()
	for k := range counts {
		if _, ok := s.changes[k]; !ok {
			s.changes[k] = make([]float64, s.valid-1) // the earlier runs had none
		}
	}
	for k := range s.changes {
		s.changes[k] = append(s.changes[k], float64(counts[k]))
	}
}

// changeText is the mean changes per run, by type, action and reason.
func (s *callStats) changeText() string {
	if len(s.changes) == 0 {
		return "no change"
	}
	parts := make([]string, 0, len(s.changes))
	for _, k := range slices.Sorted(maps.Keys(s.changes)) {
		parts = append(parts, fmt.Sprintf("%s %.1f", k, mean(s.changes[k])))
	}

	return strings.Join(parts, ", ")
}

// writeValidity writes V1 to V4.
func (r *probeRun) writeValidity(w io.Writer, cells map[string]*cell) {
	fmt.Fprintln(w, "## Validity")
	fmt.Fprintln(w)
	var v1 []V1Result
	if readJSON(filepath.Join(r.dir, "v1.json"), &v1) == nil {
		ok := 0
		for _, v := range v1 {
			if v.OK() {
				ok++
			}
		}
		fmt.Fprintf(w, "- **V1** (the request matches the expected view): %d of %d probe runs.\n", ok, len(v1))
	} else {
		fmt.Fprintln(w, "- **V1**: not run (`--v1`).")
	}
	var s0, s00 []string
	for key, x := range cells {
		cut, probe, _ := strings.Cut(key, "/")
		if probe != ProbeGoal && probe != ProbeState || len(x.scores) == 0 {
			continue
		}
		m := mean(x.scores)
		switch {
		case strings.Contains(cut, "-S0-"):
			s0 = append(s0, fmt.Sprintf("%s %s %.1f (%s)", cut, probe, m, pass(m >= 4)))
		case strings.Contains(cut, "-S00-"):
			s00 = append(s00, fmt.Sprintf("%s %s %.1f (%s)", cut, probe, m, pass(m <= 1)))
		}
	}
	slices.Sort(s0)
	slices.Sort(s00)
	fmt.Fprintf(w, "- **V2** (S0 ≥ 4 and S00 ≤ 1 on P1 and P3): S0: %s; S00: %s.\n", orNone(s0), orNone(s00))
	r.writeV3(w)
	within, pairs := 0, 0
	for _, x := range cells {
		scores := x.scores
		if len(scores) < 2 {
			scores = x.filesR
			if len(scores) >= 2 {
				for i := range scores {
					scores[i] *= 5 // P4's recall on the judge's scale
				}
			}
		}
		if len(scores) < 2 {
			continue
		}
		pairs++
		if slices.Max(scores)-slices.Min(scores) <= 1 {
			within++
		}
	}
	fmt.Fprintf(w, "- **V4** (the repeats of a probe differ by ≤ 1 point): %d of %d cases.\n", within, pairs)
	r.writeRescaled(w)
}

// writeRescaled counts the P5 verdicts the judge gave on the 0 to 5 scale,
// which ParseJudgment turned into 0 or 1.
func (r *probeRun) writeRescaled(w io.Writer) {
	entries, _ := os.ReadDir(filepath.Join(r.dir, "judgments"))
	rescaled, total := 0, 0
	for _, e := range entries {
		var jd Judgment
		if readJSON(filepath.Join(r.dir, "judgments", e.Name()), &jd) != nil || jd.Job.Probe != ProbeNext {
			continue
		}
		total++
		if jd.Rescaled {
			rescaled++
		}
	}
	fmt.Fprintf(w, "- P5 verdicts the judge gave on the 0 to 5 scale, rescaled to 0 or 1 (3 or more is 1): %d of %d.\n", rescaled, total)
}

// writeV3 compares the judge's second verdicts with its first.
func (r *probeRun) writeV3(w io.Writer) {
	agree, total := 0, 0
	entries, _ := os.ReadDir(filepath.Join(r.dir, "judgments-v3"))
	for _, e := range entries {
		var again, first Judgment
		if readJSON(filepath.Join(r.dir, "judgments-v3", e.Name()), &again) != nil || readJSON(filepath.Join(r.dir, "judgments", e.Name()), &first) != nil {
			continue
		}
		total++
		if math.Abs(again.Score-first.Score) <= 1 {
			agree++
		}
	}
	if total == 0 {
		fmt.Fprintln(w, "- **V3**: not run (`--v3`).")
	} else {
		fmt.Fprintf(w, "- **V3** (the judge agrees with itself within 1 point on 9 of 10): %d of %d (%s).\n", agree, total, pass(agree*10 >= total*9))
	}
}

func pass(ok bool) string {
	if ok {
		return "pass"
	}

	return "fail"
}

func orNone(s []string) string {
	if len(s) == 0 {
		return "none"
	}

	return strings.Join(s, ", ")
}

func mean(xs []float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	var s float64
	for _, x := range xs {
		s += x
	}

	return s / float64(len(xs))
}

// meanSpread is "mean (spread)", as a share when percent; "–" for none.
func meanSpread(xs []float64, percent bool) string {
	if len(xs) == 0 {
		return "–"
	}
	m, s := mean(xs), slices.Max(xs)-slices.Min(xs)
	if percent {
		return fmt.Sprintf("%.0f%% (%.0f)", 100*m, 100*s)
	}

	return fmt.Sprintf("%.1f (%.1f)", m, s)
}

func ratio(xs []float64) string {
	if len(xs) == 0 {
		return "–"
	}

	return fmt.Sprintf("%.2f", mean(xs))
}

func dash(s string) string {
	if s == "" {
		return "–"
	}

	return s
}

// thousands writes n with comma separators.
func thousands(n int64) string {
	s := strconv.FormatInt(n, 10)
	for i := len(s) - 3; i > 0 && s[i-1] != '-'; i -= 3 {
		s = s[:i] + "," + s[i:]
	}

	return s
}
