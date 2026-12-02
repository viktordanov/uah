package evalrun

import (
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/viktordanov/uah/internal/compaction/eval"
)

// chainKinds are the fact kinds the per-round tables show.
var chainKinds = []eval.Kind{eval.KindChanged, eval.KindFailing, eval.KindRead, eval.KindSkills}

// WriteChain prints a chained replay as Markdown tables of numbers only,
// never session content: each strategy over the sessions, each round k
// (medians over the sessions that reached it), and each session.
func WriteChain(w io.Writer, rep ChainReport) {
	fmt.Fprintf(w, "window %s, automatic limit %s; sessions %d (skipped %d)\n", count(float64(rep.Window)), count(float64(rep.Limit)), rep.Sessions, rep.Skipped)
	fmt.Fprintf(w, "summaries: %d recorded, %d cached, %d from the model, %d stubs\n\n",
		rep.Sources[SourceRecorded], rep.Sources[SourceCache], rep.Sources[SourceModel], rep.Sources[SourceStub])
	fmt.Fprintln(w, "## Strategies (rate: compactions per million tokens of raw history, median over the sessions)")
	fmt.Fprintln(w)
	header(w, "strategy", "sessions", "rounds reached", "compactions", "summary calls", "stuck", "rate")
	for _, s := range rep.Strategies {
		chains := chainsOf(rep, s.Name)
		var rounds, summaries, stuck, reached int
		var rates []float64
		for _, c := range chains {
			rounds += len(c.Rounds)
			reached = max(reached, len(c.Rounds))
			rates = append(rates, c.Rate())
			for _, r := range c.Rounds {
				summaries += b2i(r.Summary)
				stuck += b2i(r.Stuck)
			}
		}
		row(w, s.Name, strconv.Itoa(len(chains)), strconv.Itoa(reached), strconv.Itoa(rounds), strconv.Itoa(summaries), strconv.Itoa(stuck), fmt.Sprintf("%.2f", median(rates)))
	}
	for _, s := range rep.Strategies {
		writeRounds(w, rep, s)
	}
	writeSessions(w, rep)
}

// writeRounds prints one strategy's rounds 1 to rep.Rounds.
func writeRounds(w io.Writer, rep ChainReport, s Chained) {
	fmt.Fprintf(w, "\n## %s, per round (medians over the sessions that reached it)\n\n", s.Name)
	head := []string{"k", "sessions", "floor", "interval (n)", "uncached first request", "summary calls", "summary call input"}
	for _, k := range chainKinds {
		head = append(head, string(k))
	}
	head = append(head, "user messages", "first user message", "re-fetch")
	header(w, head...)
	chains := chainsOf(rep, s.Name)
	for k := 1; k <= rep.Rounds; k++ {
		var at []Round
		for _, c := range chains {
			if len(c.Rounds) >= k {
				at = append(at, c.Rounds[k-1])
			}
		}
		if len(at) == 0 {
			break
		}
		var floor, interval, miss, input []float64
		summaries := 0
		shares := map[string][]float64{}
		var first eval.Count
		for _, r := range at {
			floor = append(floor, float64(r.Floor))
			if r.Interval >= 0 {
				interval = append(interval, float64(r.Interval))
			}
			if r.Summary {
				summaries++
				input = append(input, float64(r.CallInput))
			}
			if r.Facts == nil {
				continue
			}
			miss = append(miss, float64(r.CacheMiss))
			for _, kind := range chainKinds {
				addShare(shares, string(kind), r.Facts.Recall[kind])
			}
			addShare(shares, "user", r.Facts.UserKept)
			addShare(shares, "refetch", r.Facts.Refetch)
			first = first.Add(r.Facts.FirstUser)
		}
		cells := []string{
			strconv.Itoa(k), strconv.Itoa(len(at)), count(median(floor)), intervalCell(interval),
			count(median(miss)), strconv.Itoa(summaries), count(median(input)),
		}
		for _, kind := range chainKinds {
			cells = append(cells, shareCell(shares[string(kind)], s.Opaque))
		}
		firstCell := "-"
		if first.Total > 0 {
			firstCell = fmt.Sprintf("%d of %d", first.Found, first.Total)
		}
		row(w, append(cells, shareCell(shares["user"], false), firstCell, shareCell(shares["refetch"], false))...)
	}
}

// writeSessions prints each session's compactions and rate per strategy.
func writeSessions(w io.Writer, rep ChainReport) {
	fmt.Fprintln(w, "\n## Per session: compactions (rate)")
	fmt.Fprintln(w)
	head := []string{"session", "requests", "raw tokens"}
	for _, s := range rep.Strategies {
		head = append(head, s.Name)
	}
	header(w, head...)
	var ids []string
	for _, c := range rep.Runs {
		if !slices.Contains(ids, c.Session) {
			ids = append(ids, c.Session)
		}
	}
	for _, id := range ids {
		var cells []string
		for _, s := range rep.Strategies {
			for _, c := range rep.Runs {
				if c.Session != id || c.Strategy != s.Name {
					continue
				}
				if cells == nil {
					cells = []string{fmt.Sprintf("%.8s", id), strconv.Itoa(c.Requests), count(float64(c.RawTokens))}
				}
				cells = append(cells, fmt.Sprintf("%d (%.2f)", len(c.Rounds), c.Rate()))
			}
		}
		if cells != nil {
			row(w, cells...)
		}
	}
}

// intervalCell is the median interval and how many rounds had a next
// one.
func intervalCell(intervals []float64) string {
	if len(intervals) == 0 {
		return "-"
	}

	return fmt.Sprintf("%s (%d)", count(median(intervals)), len(intervals))
}

func chainsOf(rep ChainReport, strategy string) []Chain {
	var out []Chain
	for _, c := range rep.Runs {
		if c.Strategy == strategy {
			out = append(out, c)
		}
	}

	return out
}

func addShare(shares map[string][]float64, key string, c eval.Count) {
	if c.Total > 0 {
		shares[key] = append(shares[key], c.Share())
	}
}

func shareCell(shares []float64, opaque bool) string {
	switch {
	case opaque:
		return "n/a"
	case len(shares) == 0:
		return "-"
	}

	return fmt.Sprintf("%.0f%%", 100*median(shares))
}

// header prints a table's head and its rule.
func header(w io.Writer, head ...string) {
	row(w, head...)
	row(w, slices.Repeat([]string{"---"}, len(head))...)
}

func row(w io.Writer, cells ...string) {
	fmt.Fprintln(w, "| "+strings.Join(cells, " | ")+" |")
}

func b2i(b bool) int {
	if b {
		return 1
	}

	return 0
}

func median(xs []float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	s := slices.Sorted(slices.Values(xs))
	if len(s)%2 == 1 {
		return s[len(s)/2]
	}

	return (s[len(s)/2-1] + s[len(s)/2]) / 2
}

// count is n rounded, with thousands separators.
func count(f float64) string {
	n := int64(f + 0.5)
	s := strconv.FormatInt(n, 10)
	for i := len(s) - 3; i > 0 && s[i-1] != '-'; i -= 3 {
		s = s[:i] + "," + s[i:]
	}

	return s
}
