package evalrun

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/viktordanov/uah-core/harness/llm"

	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/compaction/eval"
	"github.com/viktordanov/uah/internal/sessionfile"
)

// ChainOptions configure a chained replay.
type ChainOptions struct {
	// Scratch holds the sessions while they are captured ("": a temporary
	// directory).
	Scratch    string
	Summaries  *Summaries
	Strategies []Chained
	// Window is the context window (0: 272,000, Codex's); the automatic
	// limit is 90% of it.
	Window int64
	// Progress, when set, gets a line per session (IDs and counts only).
	Progress io.Writer
	// CaptureTimeout bounds the capture of one whole session (0: ten
	// minutes).
	CaptureTimeout time.Duration
	// Rounds is how many rounds are measured in full (0: ChainRounds);
	// later rounds are only counted.
	Rounds int
	// Verify checks the running estimate against the rewritten request at
	// every request point, for tests: slow on long sessions.
	Verify bool
	// MaxRounds stops each chain after this many compactions (0: none), so
	// a live run pays only for the rounds it needs.
	MaxRounds int
	// Remote is the provider's remote compaction, for a strategy that
	// makes a real one (nil: none).
	Remote RemoteFor
	// Prompted gives the summaries for a strategy with its own prompt
	// (Chained.Prompt); nil, or a nil result, uses Summaries.
	Prompted func(prompt string) *Summaries
	// Concurrency is how many strategies replay a session at once (0: all
	// of them), which bounds the live calls they make at once.
	Concurrency int
}

// ChainRounds is how many rounds a chained replay measures by default.
const ChainRounds = 10

// chainCaptureTimeout bounds the capture of a whole session by default.
const chainCaptureTimeout = 10 * time.Minute

// ChainReport is what a chained replay found.
type ChainReport struct {
	Sessions, Skipped int
	Window, Limit     int64
	Rounds            int
	Strategies        []Chained
	// Runs are each strategy's chain on each session, by session then
	// strategy.
	Runs    []Chain
	Sources map[string]int
}

// Chain is one strategy's replay of one session.
type Chain struct {
	Session, Strategy string
	// Requests are the session's model requests the replay walked, and
	// RawTokens its whole history's estimate.
	Requests  int
	RawTokens int64
	Rounds    []Round
}

// Compactions per million raw tokens of history.
func (c Chain) Rate() float64 {
	if c.RawTokens == 0 {
		return 0
	}

	return float64(len(c.Rounds)) * 1e6 / float64(c.RawTokens)
}

// Round is the k-th compaction of a chain.
type Round struct {
	K int
	// At is the raw history's estimate when it compacted; Before the
	// request's estimate (with the latest record) and Floor after.
	At, Before, Floor int64
	// Interval is the raw history the session added before the next
	// compaction (-1: none followed).
	Interval int64
	// Summary is whether it made a summary call, and CallInput the call's
	// input.
	Summary   bool
	CallInput int64
	// CacheMiss is the first request's tokens after the prefix it shares
	// with the request before the compaction.
	CacheMiss int64
	// Stuck is a compaction that left the context at or above the limit:
	// the replay compacts again only after the next user message, as the
	// engine stops automatic compaction for the run.
	Stuck bool
	// Facts are eval.Measure's, with the raw history as the case's request
	// before (nil after the measured rounds).
	Facts *eval.Result
	// Point is the index in the history of the request point where it
	// compacted: the record covers items of history[:Point], and the
	// request it rewrote is that one. Record is the record it made.
	Point  int
	Record *compaction.Record
}

// RunChain replays each session of target with each strategy: the whole
// history is captured once, and at every point where the session sent a
// model request the strategy's latest record rewrites the history so far;
// when that reaches the automatic limit, the strategy compacts.
func RunChain(ctx context.Context, target string, opts ChainOptions) (ChainReport, error) {
	dir, ids, err := Sessions(target)
	if err != nil {
		return ChainReport{}, err
	}
	if opts.Scratch == "" {
		if opts.Scratch, err = os.MkdirTemp("", "uah-compaction-chain-"); err != nil {
			return ChainReport{}, fmt.Errorf("failed to make a scratch directory: %w", err)
		}
		defer os.RemoveAll(opts.Scratch)
	}
	if opts.Window == 0 {
		opts.Window = compaction.DefaultContextWindow
	}
	if opts.Summaries == nil {
		opts.Summaries = &Summaries{}
	}
	if opts.CaptureTimeout == 0 {
		opts.CaptureTimeout = chainCaptureTimeout
	}
	if opts.Rounds == 0 {
		opts.Rounds = ChainRounds
	}
	env := opts.env()
	rep := ChainReport{Window: env.Window, Limit: env.Limit, Rounds: opts.Rounds, Strategies: opts.Strategies}
	for _, id := range ids {
		start := time.Now()
		history, est, err := captureWhole(ctx, opts, dir, id)
		if err != nil {
			rep.Skipped++
			if opts.Progress != nil {
				fmt.Fprintf(opts.Progress, "session %.8s: skipped: %v\n", id, err)
			}

			continue
		}
		if err := opts.Summaries.Record(dir, id); err != nil {
			return rep, err
		}
		env := env
		env.Estimate = est
		runs, err := replaySession(ctx, id, history, opts, env)
		if err != nil {
			return rep, err
		}
		rep.Runs = append(rep.Runs, runs...)
		rep.Sessions++
		if opts.Progress != nil {
			fmt.Fprintf(opts.Progress, "session %.8s: %d items, %d requests, %s\n", id, len(history), len(requestPoints(history)), time.Since(start).Round(time.Second))
		}
	}
	rep.Sources = opts.Summaries.Sources

	return rep, nil
}

// env is the strategies' environment for the options, with their defaults
// set; the estimator is the session's.
func (opts ChainOptions) env() Env {
	return Env{Window: opts.Window, Limit: compaction.AutoLimit(opts.Window, compaction.DefaultAutoPercent), Summaries: opts.Summaries, Remote: opts.Remote}
}

// CaptureHistory is the whole history of the session id in dir, as the
// chained replay walks it, captured in scratch, with the estimator for the
// session's requests.
func CaptureHistory(ctx context.Context, scratch, dir, id string) ([]llm.Item, compaction.Estimator, error) {
	return captureWhole(ctx, ChainOptions{Scratch: scratch, CaptureTimeout: chainCaptureTimeout}, dir, id)
}

// ReplayHistory runs the strategies of opts on one session's history, as
// RunChain does after its capture, with the session's estimator. Window,
// Summaries and Rounds take their defaults when unset.
func ReplayHistory(ctx context.Context, id string, history []llm.Item, est compaction.Estimator, opts ChainOptions) ([]Chain, error) {
	if opts.Window == 0 {
		opts.Window = compaction.DefaultContextWindow
	}
	if opts.Summaries == nil {
		opts.Summaries = &Summaries{}
	}
	if opts.Rounds == 0 {
		opts.Rounds = ChainRounds
	}
	env := opts.env()
	env.Estimate = est

	return replaySession(ctx, id, history, opts, env)
}

// captureWhole captures the session's whole history: the request after
// its last item, without the capture's own message; and the estimator for
// the session's requests (estimates.at).
func captureWhole(ctx context.Context, opts ChainOptions, dir, id string) ([]llm.Item, compaction.Estimator, error) {
	_, page, err := sessionfile.Read(filepath.Join(dir, id+".session.jsonl"), 0, 0)
	if err != nil {
		return nil, compaction.Estimator{}, fmt.Errorf("failed to read session %s: %w", id, err)
	}
	if len(page.Items) == 0 {
		return nil, compaction.Estimator{}, errors.New("the session has no items")
	}
	last := page.Items[len(page.Items)-1]
	page.Items = nil
	history, tools, err := CaptureRequest(ctx, opts.Scratch, dir, id, Point{Seq: last.Sequence, At: last.RecordedAt}, opts.CaptureTimeout)
	if err != nil {
		return nil, compaction.Estimator{}, err
	}
	ests, err := readEstimates(ctx, dir, id)
	if err != nil {
		return nil, compaction.Estimator{}, err
	}

	return withoutCapture(history), ests.at(last.Sequence, tools), nil
}

// withoutCapture is a captured request without the capture's own message
// and what the engine put after it: a configuration update, when the
// capture's effort differs from the session's last.
func withoutCapture(history []llm.Item) []llm.Item {
	for i := len(history) - 1; i >= max(1, len(history)-3); i-- {
		if m, ok := history[i].Data.(llm.Message); ok && compaction.IsUserMessage(history[i]) && m.Text == probeMessage {
			return history[:i]
		}
	}

	return history
}

// replaySession runs every strategy on one session's history, in
// parallel, at most opts.Concurrency at once: they share nothing but the
// summaries, which lock.
func replaySession(ctx context.Context, id string, history []llm.Item, opts ChainOptions, env Env) ([]Chain, error) {
	r := newReplay(history, env.Estimate)
	runs := make([]Chain, len(opts.Strategies))
	errs := make([]error, len(opts.Strategies))
	n := opts.Concurrency
	if n <= 0 {
		n = max(1, len(opts.Strategies))
	}
	sem := make(chan struct{}, n)
	var wg sync.WaitGroup
	for i, s := range opts.Strategies {
		wg.Go(func() {
			sem <- struct{}{}
			defer func() { <-sem }()
			env := env
			if s.Prompt != "" && opts.Prompted != nil {
				if sums := opts.Prompted(s.Prompt); sums != nil {
					env.Summaries = sums
				}
			}
			runs[i], errs[i] = r.run(ctx, s, env, opts)
			runs[i].Session = id
		})
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			return nil, fmt.Errorf("strategy %s on session %.8s: %w", opts.Strategies[i].Name, id, err)
		}
	}

	return runs, nil
}

// replay is one session's history, ready to walk.
type replay struct {
	history []llm.Item
	// est estimates the session's requests; a request's estimate is the
	// items' and est.Tools.
	est compaction.Estimator
	// cum[i] is the estimate of history[:i].
	cum    []int64
	points []int
	// callAt are the indexes of the tool calls, and calls the calls.
	callAt []int
	calls  []llm.ToolCall
	// lateFrom[i] is, for a tool result, the index of its call (-1
	// otherwise). A result that comes after a compaction covered its call
	// (a late one) is a note after Apply, so the running estimate is
	// computed again then.
	lateFrom []int
}

func newReplay(history []llm.Item, est compaction.Estimator) *replay {
	r := &replay{history: history, est: est, cum: make([]int64, len(history)+1), points: requestPoints(history), lateFrom: make([]int, len(history))}
	callIndex := map[string]int{}
	for i, item := range history {
		r.cum[i+1] = r.cum[i] + est.Tokens(history[i:i+1])
		r.lateFrom[i] = -1
		switch d := item.Data.(type) {
		case llm.ToolCall:
			r.callAt, r.calls = append(r.callAt, i), append(r.calls, d)
			callIndex[d.CallID] = i
		case llm.ToolResult:
			if at, ok := callIndex[d.CallID]; ok {
				r.lateFrom[i] = at
			}
		}
	}

	return r
}

// later are the tool calls the session made from index p on.
func (r *replay) later(p int) []llm.ToolCall {
	for i, at := range r.callAt {
		if at >= p {
			return r.calls[i:]
		}
	}

	return nil
}

// userAfter reports whether a user message (not a heartbeat) is among
// history[from:to]: a new run, in which the engine compacts again.
func (r *replay) userAfter(from, to int) bool {
	for _, item := range r.history[from:to] {
		if compaction.IsUserMessage(item) && !compaction.IsHeartbeat(item) {
			return true
		}
	}

	return false
}

// run walks the request points with one strategy. The request's estimate
// is kept running: the view's estimate after the latest compaction plus
// the raw items added since, which is what applying the record gives
// (Verify checks it).
func (r *replay) run(ctx context.Context, s Chained, env Env, opts ChainOptions) (Chain, error) {
	rounds, verify := opts.Rounds, opts.Verify
	c := Chain{Strategy: s.Name, Requests: len(r.points), RawTokens: r.cum[len(r.history)]}
	var rec *compaction.Record
	base, mark := r.est.Tools, 0 // the request's estimate at history[:mark]
	var item int64               // the tokens of rec's remote item, while rec carries one
	stuckAt := -1
	for _, p := range r.points {
		if err := ctx.Err(); err != nil {
			return c, err
		}
		est, err := r.estimate(p, rec, item, &base, &mark)
		if err != nil {
			return c, err
		}
		if verify {
			if err := r.verify(p, rec, item, est); err != nil {
				return c, err
			}
		}
		if stuckAt >= 0 {
			if !r.userAfter(stuckAt, p) {
				continue
			}
			stuckAt = -1
		}
		in := r.history[:p]
		if est < env.Limit || compaction.Coverable(in) <= covered(rec) {
			continue
		}
		next, call, err := s.Compactor.Compact(ctx, in, rec, env)
		if errors.Is(err, errNothingToCover) {
			continue
		}
		if err != nil {
			return c, err
		}
		view, err := compaction.Apply(in, next)
		if err != nil {
			return c, fmt.Errorf("failed to apply the new record: %w", err)
		}
		item = remoteItemTokens(rec, next, item)
		round := Round{K: len(c.Rounds) + 1, At: r.cum[p], Before: est, Floor: r.request(view, &next, item), Interval: -1, Summary: call > 0, CallInput: call, Point: p, Record: &next}
		if round.K <= rounds {
			if err := r.measure(&round, rec, view, env); err != nil {
				return c, err
			}
		}
		if round.Floor >= env.Limit {
			round.Stuck, stuckAt = true, p
		}
		if n := len(c.Rounds); n > 0 {
			c.Rounds[n-1].Interval = round.At - c.Rounds[n-1].At
		}
		c.Rounds = append(c.Rounds, round)
		rec, base, mark = &next, round.Floor, p
		if opts.MaxRounds > 0 && len(c.Rounds) >= opts.MaxRounds {
			break
		}
	}

	return c, nil
}

// estimate is the request's estimate at the point p: the view's at mark
// (base) and the raw items since, or the view's again when a late tool
// result there detaches from a covered call, which moves base and mark.
func (r *replay) estimate(p int, rec *compaction.Record, item int64, base *int64, mark *int) (int64, error) {
	if rec == nil || !r.detaches(*mark, p, rec.Covered) {
		return *base + r.cum[p] - r.cum[*mark], nil
	}
	view, err := compaction.Apply(r.history[:p], *rec)
	if err != nil {
		return 0, fmt.Errorf("failed to apply the latest record: %w", err)
	}
	*base, *mark = r.request(view, rec, item), p

	return *base, nil
}

// request is the estimate of a request that rec rewrote into view. A
// remote compaction's placeholder is priced as the item the provider gets
// in its place, item tokens (compaction.RemoteItemExtra, as the remote
// record's Stats.After).
func (r *replay) request(view []llm.Item, rec *compaction.Record, item int64) int64 {
	n := r.est.Request(view)
	if rec != nil && len(rec.Remote) > 0 {
		n += compaction.RemoteItemExtra(*rec, item)
	}

	return n
}

// remoteItemTokens are the tokens of next's remote item: the remote call's
// output when next brought a new item, the latest's (item) when next
// carries that one on (an elision pass on top of a remote compaction,
// whose stats are the pass's), and none without an item.
func remoteItemTokens(latest *compaction.Record, next compaction.Record, item int64) int64 {
	switch {
	case len(next.Remote) == 0:
		return 0
	case latest != nil && bytes.Equal(latest.Remote, next.Remote):
		return item
	case next.Stats != nil:
		return next.Stats.SummaryTokens
	}

	return 0
}

// measure adds a measured round's facts and cache miss: the request at its
// point, rewritten by the latest record (nil: none), against the view the
// new record gives.
func (r *replay) measure(round *Round, latest *compaction.Record, view []llm.Item, env Env) error {
	in := r.history[:round.Point]
	before := in
	if latest != nil {
		var err error
		if before, err = compaction.Apply(in, *latest); err != nil {
			return fmt.Errorf("failed to apply the latest record: %w", err)
		}
	}
	round.CacheMiss = eval.CacheMiss(before, view, r.est)
	facts := eval.Measure(eval.Case{Before: in, Later: r.later(round.Point), Window: env.Window, Estimate: r.est}, view)
	round.Facts = &facts

	return nil
}

// detaches reports whether a tool result among history[from:to] belongs
// to a call among the first covered items after the system message, which
// Apply turns into a note.
func (r *replay) detaches(from, to, covered int) bool {
	for i := from; i < to; i++ {
		if at := r.lateFrom[i]; at >= 1 && at < 1+covered {
			return true
		}
	}

	return false
}

// verify checks the running estimate est at the request point p against
// the request the record rewrites.
func (r *replay) verify(p int, rec *compaction.Record, item, est int64) error {
	view := r.history[:p]
	if rec != nil {
		var err error
		if view, err = compaction.Apply(view, *rec); err != nil {
			return err
		}
	}
	if got := r.request(view, rec, item); got != est {
		return fmt.Errorf("the running estimate at item %d is %d, the request's %d", p, est, got)
	}

	return nil
}

// requestPoints are the indexes where the session sent a model request:
// before each run of items the model produced.
func requestPoints(history []llm.Item) []int {
	var out []int
	for i := 2; i < len(history); i++ {
		if modelMade(history[i]) && !modelMade(history[i-1]) {
			out = append(out, i)
		}
	}

	return out
}

// modelMade reports whether the model produced the item.
func modelMade(item llm.Item) bool {
	switch d := item.Data.(type) {
	case llm.Message:
		return d.Role == llm.RoleAssistant
	case llm.ToolCall, llm.Reasoning:
		return true
	}

	return false
}
