package compaction

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/viktordanov/uah-core/harness/llm"
)

//go:embed prompts/hybrid.md
var hybridPromptFile string

// HybridPrompt is the hybrid strategy's summary prompt: uah's sections
// (Prompt), for one stretch of the session's raw history.
var HybridPrompt = strings.TrimSpace(hybridPromptFile)

// StrategyHybrid is the hybrid strategy's compaction (Hybrid).
const StrategyHybrid Method = "hybrid"

// LogMaxTokens caps the hybrid strategy's summary log: past it, the
// oldest entries are merged.
const LogMaxTokens = 12_000

// The hybrid strategy's summary calls: the share of the window, in
// eighths, a stretch's request may take before it is split, and the size,
// in bytes, over which a merge's tool outputs become stubs (research.md,
// strategy 4: short results stay whole).
const (
	hybridChunkEighths = 7
	hybridMaskBytes    = 1000
)

// LogEntry is one entry of the hybrid strategy's summary log: the summary
// of the raw items From to To after the system message (offsets, as
// Record.Covered counts them).
type LogEntry struct {
	From int    `json:"from"`
	To   int    `json:"to"`
	Text string `json:"text"`
}

// Hybrid is the hybrid compaction strategy (ledger item 164's S4). Each
// compaction makes, in one batch, with no edits between compactions:
//
//  1. Pinned user words (H13): the covered user messages, the oldest
//     protected, up to PinTokens (Record.Pin, Pinned).
//  2. A summary log from the raw history (H14): only the stretch covered
//     since the last compaction is summarized, from its raw items, and
//     appended to the log; a summary is never summarized. Past LogTokens,
//     the oldest entries are merged by summarizing their raw items again,
//     with long tool outputs as stubs, split when over the window.
//  3. The state from all the raw covered items (HybridState): the changed
//     files, the attempts that failed (H11), the files read, the skills
//     and subagents, and the bodies of the skills used, loaded again.
//  4. The last KeepCalls tool calls verbatim after it.
//
// A /clear drops everything, as Automatic's. It never elides.
type Hybrid struct {
	// KeepCalls leaves the last tool calls verbatim (0: DefaultKeepCalls).
	KeepCalls int
	// PinTokens caps the pinned user messages (0: PinMaxTokens, at most an
	// eighth of the window), and LogTokens the summary log (0:
	// LogMaxTokens). The skills loaded again take ReloadSkillsTokens at
	// most, and at most a tenth of the window.
	PinTokens, LogTokens int
	// ShellChanged gives the files a Bash command writes, for the changed
	// files (nil: apply_patch's only).
	ShellChanged func(command string) []string
}

func (h Hybrid) keepCalls() int { return orDefault(h.KeepCalls, DefaultKeepCalls) }
func (h Hybrid) logTokens() int { return orDefault(h.LogTokens, LogMaxTokens) }

// pinTokens is the cap on pinned user messages in a window: PinTokens, or
// PinMaxTokens but at most an eighth of the window.
func (h Hybrid) pinTokens(window int64) int {
	if h.PinTokens > 0 {
		return h.PinTokens
	}

	return windowShare(PinMaxTokens, window, 8)
}

// windowShare is limit, but at most the 1/nth of a known window.
func windowShare(limit int, window int64, n int64) int {
	if window <= 0 {
		return limit
	}

	return int(max(min(int64(limit), window/n), 1))
}

// orDefault is v, or def when v is not positive.
func orDefault(v, def int) int {
	if v > 0 {
		return v
	}

	return def
}

// Compact makes the next record; see Hybrid.
func (h Hybrid) Compact(ctx context.Context, req Request, env Env) (Record, error) {
	if req.Trigger == TriggerClear {
		return clearAll(req)
	}
	req = req.withUniqueElisions()
	env.Settings.KeepCalls = h.keepCalls()
	covered := coverage(req, env)
	if covered == 0 {
		return Record{}, ErrNothingToCompact
	}
	if env.Summarize == nil {
		return Record{}, errors.New("the compaction has no summary call")
	}
	s := &logWriter{input: req.Input, env: env}
	log, from := priorLog(req)
	if from < covered {
		entries, err := s.write(ctx, from, covered, false)
		if err != nil {
			return Record{}, err
		}
		log = append(log, entries...)
	}
	log, err := s.merge(ctx, log, h.logTokens())
	if err != nil {
		return Record{}, err
	}
	rec, err := NewRecordCovering(req.Input, covered, RenderLog(log), req.Trigger, env.summaryModel(), time.Now().UTC())
	if err != nil {
		return Record{}, err
	}
	rec.Log, rec.Pin, rec.Focus = log, h.pinTokens(env.Window), strings.TrimSpace(req.Focus)
	if err := carry(&rec, req); err != nil {
		return Record{}, err
	}
	rec.Ledger = HybridState(req.Input[1+rec.Floor:1+rec.Covered], rec.Focus, windowShare(ReloadSkillsTokens, env.Window, 10), h.ShellChanged)
	stats := measure(req, rec, StrategyHybrid, env.Estimator())
	stats.SummaryTokens, stats.LedgerTokens = int64(ApproxTokens(rec.Summary)), int64(ApproxTokens(rec.Ledger))
	stats.Call, stats.Elided = UsageOf(s.usage), len(rec.Elided)+len(rec.Deleted)
	rec.Stats = &stats

	return rec, nil
}

// priorLog is the latest record's summary log, when it is the hybrid
// strategy's and still fits the history, and the offset where the new
// stretch starts: the log's end, else the latest record's floor (a
// /clear's, or 0).
func priorLog(req Request) ([]LogEntry, int) {
	if req.Latest == nil {
		return nil, 0
	}
	floor := latestFloor(req)
	start := min(req.Latest.Floor, floor)
	log := req.Latest.Log
	if len(log) == 0 || log[0].From < start || log[len(log)-1].To > floor {
		return nil, start
	}

	return slices.Clone(log), log[len(log)-1].To
}

// logWriter writes the summary log's entries from the raw history, and
// sums what its calls used.
type logWriter struct {
	input []llm.Item
	env   Env
	usage llm.Usage
}

// write summarizes the raw items from to to (offsets after the system
// message), split at model responses into stretches that fit the window,
// one entry each. masked stubs the tool outputs over hybridMaskBytes
// first, for a merge.
func (s *logWriter) write(ctx context.Context, from, to int, masked bool) ([]LogEntry, error) {
	items := s.items(from, to, masked)
	var out []LogEntry
	for _, c := range s.split(items) {
		view := append([]llm.Item{s.input[0]}, detachOrphans(items[c[0]:c[1]])...)
		sum, err := s.env.Summarize(ctx, view)
		if err != nil {
			return nil, err
		}
		s.add(sum.Usage)
		out = append(out, LogEntry{From: from + c[0], To: from + c[1], Text: strings.TrimSpace(sum.Text)})
	}

	return out, nil
}

// items are the raw items from to to, with the long tool outputs as stubs
// when masked.
func (s *logWriter) items(from, to int, masked bool) []llm.Item {
	items := s.input[1+from : 1+to]
	if !masked {
		return items
	}
	calls := map[string]llm.ToolCall{}
	out := slices.Clone(items)
	for i, item := range out {
		switch d := item.Data.(type) {
		case llm.ToolCall:
			calls[d.CallID] = d
		case llm.ToolResult:
			if c, ok := calls[d.CallID]; ok && len(ResultText(d)) > hybridMaskBytes {
				out[i].Data = Stub(c, d)
			}
		}
	}

	return out
}

// split cuts items into stretches, [start, end) pairs, whose summary
// request fits hybridChunkEighths of the window, at the starts of model
// responses and user turns, so a call stays with its output. A stretch
// with no cut that fits goes alone; the summary call trims it.
func (s *logWriter) split(items []llm.Item) [][2]int {
	est := s.env.Estimator()
	est.Tools = 0
	budget := s.env.Window*hybridChunkEighths/8 - est.Tokens(s.input[:1]) - int64(ApproxTokens(HybridPrompt))
	if s.env.Window <= 0 || budget <= 0 {
		return [][2]int{{0, len(items)}}
	}
	cum := make([]int64, len(items)+1)
	var bounds []int
	for i, item := range items {
		cum[i+1] = cum[i] + est.Tokens(items[i:i+1])
		if i > 0 && startsTurn(items[i-1], item) {
			bounds = append(bounds, i)
		}
	}
	bounds = append(bounds, len(items))
	var out [][2]int
	start, cand := 0, 0
	for _, b := range bounds {
		if cum[b]-cum[start] <= budget {
			cand = b

			continue
		}
		if cand > start {
			out, start = append(out, [2]int{start, cand}), cand
		}
		if cum[b]-cum[start] <= budget {
			cand = b

			continue
		}
		out, start, cand = append(out, [2]int{start, b}), b, b
	}
	if start < len(items) {
		out = append(out, [2]int{start, len(items)})
	}

	return out
}

// startsTurn reports whether item starts a model response or a user turn
// after prev.
func startsTurn(prev, item llm.Item) bool {
	return (modelGenerated(item) && !modelGenerated(prev)) || (IsUserMessage(item) && !IsUserMessage(prev))
}

// merge merges the log's oldest entries while it is over maxTokens: the
// older half (two at least) are summarized again from their raw items,
// with the long tool outputs as stubs. It stops when a merge would not
// make fewer entries.
func (s *logWriter) merge(ctx context.Context, log []LogEntry, maxTokens int) ([]LogEntry, error) {
	for len(log) >= 2 && ApproxTokens(RenderLog(log)) > maxTokens {
		k := max(2, len(log)/2)
		from, to := log[0].From, log[k-1].To
		if len(s.split(s.items(from, to, true))) >= k {
			break
		}
		merged, err := s.write(ctx, from, to, true)
		if err != nil {
			return nil, err
		}
		log = append(merged, log[k:]...)
	}

	return log, nil
}

func (s *logWriter) add(u llm.Usage) {
	s.usage.InputTokens += u.InputTokens
	s.usage.CachedInputTokens += u.CachedInputTokens
	s.usage.OutputTokens += u.OutputTokens
	s.usage.ReasoningTokens += u.ReasoningTokens
}

// RenderLog is the summary log as the model reads it: one entry's text
// alone, or each entry as a part, oldest first, with a note that only the
// latest part's state and next step are current.
func RenderLog(log []LogEntry) string {
	switch len(log) {
	case 0:
		return ""
	case 1:
		return log[0].Text
	}
	var b strings.Builder
	b.WriteString("The summary log: each part summarizes one stretch of the session from its raw history, oldest first. Only the latest part's state and next step are current; an earlier part's are history.\n")
	for i, e := range log {
		when := "earlier"
		if i == len(log)-1 {
			when = "latest"
		}
		fmt.Fprintf(&b, "\n<summary_part n=\"%d\" of=\"%d\" when=\"%s\">\n%s\n</summary_part>\n", i+1, len(log), when, e.Text)
	}

	return strings.TrimRight(b.String(), "\n")
}
