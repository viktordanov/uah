package embedded

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/viktordanov/uagent/core"

	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/contextprep"
	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/goal"
	"github.com/viktordanov/uah/internal/mcp"
	"github.com/viktordanov/uah/internal/review"
	"github.com/viktordanov/uah/internal/session"
)

// keepEntries is how many of the session's latest transcript entries the
// auto-reviewer may see, besides the first user message; the reviewer
// trims them to its own budget.
const keepEntries = 200

// transcript keeps what the auto-reviewer needs from the session's events,
// in order: the user's messages and answers to the agent's questions
// (trusted), and the tool calls and their short results without output
// (untrusted). It also holds the session's review conversation, which
// continues across the session's runs.
//
// The observer records each session item as it is persisted (record), so
// the order against an accepted /clear is exact. A clear starts a new
// epoch: what the earlier one recorded is dropped, and so is every late
// event of its calls. A review carries the epoch its call was made in
// (withEpoch); one from an earlier epoch sees nothing and commits to no
// conversation.
type transcript struct {
	mu      sync.Mutex
	entries []review.Entry
	// start is the number of entries[0] in the session.
	start int
	// first is the session's first user message, entry firstAt.
	first   *review.Entry
	firstAt int
	// epoch counts accepted clears.
	epoch uint64
	// calls are the calls not yet finished (a question that finished well,
	// until its answers), by the epoch each was made in and its ID.
	calls map[reviewedCall]bool
	// unanswered counts the user messages since the last model response.
	// The main agent keeps those through a clear, and the reviewer cannot
	// tell exactly which, so held makes desktop reviews ask the user until
	// a user message of the new epoch. Answers it cannot place hold too.
	unanswered int
	held       bool
	// onUser closes the run's reviewer's circuit breaker at a new user turn;
	// onUserRun is which run set it (setOnUser).
	onUser    func()
	onUserRun uint64

	// conv is replaced at a /clear. A review already running keeps the
	// conversation it started on and cannot write into the new one.
	conv *review.Conversation
}

type reviewedCall struct {
	epoch uint64
	id    string
}

func newTranscript() *transcript {
	return &transcript{calls: map[reviewedCall]bool{}, conv: &review.Conversation{}}
}

// reset starts the reviewer's view again at a /clear. The user's earlier
// messages, the calls and the review conversation belong to the context
// the clear discarded, so they cannot authorize anything after it.
func (t *transcript) reset() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.epoch++
	t.held = t.held || t.unanswered > 0
	t.entries, t.start, t.first, t.firstAt, t.unanswered = nil, 0, nil, 0, 0
	t.conv = &review.Conversation{}
}

// place reports whether a call's event belongs to this epoch (now) or only
// to an earlier one (old); both when the ID is open in each.
func (t *transcript) place(id string) (now, old bool) {
	for k := range t.calls {
		if k.id == id {
			now, old = now || k.epoch == t.epoch, old || k.epoch != t.epoch
		}
	}

	return now, old
}

// end forgets the call's every open key.
func (t *transcript) end(id string) {
	maps.DeleteFunc(t.calls, func(k reviewedCall, _ bool) bool { return k.id == id })
}

// observe records events, those of one item together, so no clear splits
// them between epochs.
func (t *transcript) observe(events ...core.Event) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, e := range events {
		t.observeLocked(e)
	}
}

func (t *transcript) observeLocked(e core.Event) {
	switch v := e.(type) {
	case core.UserMessage:
		v.Text = session.UserText(v.ID, v.Text)
		if v.Text == "" {
			return
		}
		if contextprep.IsPrepared(v.Text) {
			return // uah's, not the user's, in a session from before the developer role
		}
		if kind, _ := goal.Parse(v.Text); kind != goal.KindNone && kind != goal.KindUser {
			return // the goal's continuation or steering, uah's; the user's goal change stays
		}
		// The user's words without the MCP resources the message names,
		// which a server wrote.
		t.addLocked(review.Entry{Kind: review.EntryUser, Text: mcp.WithoutResources(v.Text)})
		t.unanswered++
		t.held = false
		if t.onUser != nil {
			t.onUser()
		}
	case core.ModelResponded:
		t.unanswered = 0
	case engine.QuestionsAnswered:
		t.answeredLocked(v)
	case core.ToolCalled:
		t.callLocked(v.CallID, v.Name, v.Arguments)
	case core.ToolFinished:
		t.finishedLocked(v)
	}
}

// answeredLocked records the answers to a question of this epoch as the
// user's words, as Codex keeps request_user_input answers for its
// guardian (VerifiedAnswer), and drops those of the discarded context's.
func (t *transcript) answeredLocked(v engine.QuestionsAnswered) {
	now, old := t.place(v.CallID)
	text := answeredText(v)
	switch {
	case now == old:
		// The question cannot be placed (open in both epochs, or in
		// neither, as after a restart): its answers inform the reviewer
		// but authorize nothing.
		t.held = true
		if text != "" {
			t.addLocked(review.Entry{Kind: review.EntryResult, Tool: engine.QuestionToolName, Text: text})
		}

		return
	case old:
		t.end(v.CallID)

		return
	}
	t.end(v.CallID)
	if text != "" {
		t.addLocked(review.Entry{Kind: review.EntryUser, Text: text})
	}
}

// finishedLocked records a call's result, unless the call was the
// discarded context's or which call it ends is unknown.
func (t *transcript) finishedLocked(v core.ToolFinished) {
	now, old := t.place(v.CallID)
	if now && old {
		return
	}
	// A question that finished well waits for its answers.
	if v.Name != engine.QuestionToolName || !v.OK {
		t.end(v.CallID)
	}
	if !old {
		t.addLocked(review.Entry{Kind: review.EntryResult, Tool: v.Name, Text: cmp.Or(v.Detail, "done")})
	}
}

// setOnUser makes reset the session's breaker reset until the returned
// func, which the run calls as it ends, unsets it. The transcript lives as
// long as the session; the reviewer holds the run's model client, and
// through it the run's whole history, which would otherwise stay in memory
// between runs. A later run's reset stays.
func (t *transcript) setOnUser(reset func()) (unset func()) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.onUserRun++
	run := t.onUserRun
	t.onUser = reset

	return func() {
		t.mu.Lock()
		defer t.mu.Unlock()
		if t.onUserRun == run {
			t.onUser = nil
		}
	}
}

// callLocked records a call once.
func (t *transcript) callLocked(id, name, arguments string) {
	key := reviewedCall{t.epoch, id}
	if t.calls[key] {
		return
	}
	t.calls[key] = true
	t.addLocked(review.Entry{Kind: review.EntryCall, Tool: name, Text: arguments})
}

// addLocked appends an entry, keeping the first user message and the
// latest keepEntries.
func (t *transcript) addLocked(e review.Entry) {
	if t.first == nil && e.Kind == review.EntryUser {
		t.first, t.firstAt = &e, t.start+len(t.entries)
	}
	t.entries = append(t.entries, e)
	if drop := len(t.entries) - keepEntries; drop > 0 {
		t.entries = slices.Delete(t.entries, 0, drop)
		t.start += drop
	}
}

func (t *transcript) snapshot() review.Transcript {
	out, _, _ := t.view(context.Background())

	return out
}

type epochKey struct{}

// withEpoch marks a decision's context with the epoch of the response
// whose call it decides.
func (t *transcript) withEpoch(ctx context.Context) context.Context {
	t.mu.Lock()
	defer t.mu.Unlock()

	return context.WithValue(ctx, epochKey{}, t.epoch)
}

// view is the transcript with the conversation it belongs to, taken
// together so a /clear cannot pair old entries with a new conversation,
// for a decision under ctx. A call from an earlier epoch (withEpoch) gets
// neither. current reports, later, whether the epoch is still this one.
func (t *transcript) view(ctx context.Context) (review.Transcript, *review.Conversation, func() bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	epoch, ok := ctx.Value(epochKey{}).(uint64)
	if !ok {
		epoch = t.epoch
	}
	current := func() bool {
		t.mu.Lock()
		defer t.mu.Unlock()

		return t.epoch == epoch
	}
	if epoch != t.epoch {
		return review.Transcript{}, nil, current
	}
	out := review.Transcript{Entries: slices.Clone(t.entries), Start: t.start}
	if t.first != nil && t.firstAt < t.start {
		first := *t.first
		out.First, out.FirstAt = &first, t.firstAt
	}

	return out, t.conv, current
}

// holding reports whether desktop reviews must ask the user: a clear kept
// input the reviewer cannot see, or answers it could not place.
func (t *transcript) holding() bool {
	t.mu.Lock()
	defer t.mu.Unlock()

	return t.held
}

// answeredText is the user's answers to the agent's questions, as Codex
// words a verified answer: each question, the chosen option's description,
// and the answer; "" when nothing was answered.
func answeredText(e engine.QuestionsAnswered) string {
	var b strings.Builder
	for _, q := range e.Questions {
		answers := slices.DeleteFunc(slices.Clone(e.Answers[q.ID].Answers), func(a string) bool { return strings.TrimSpace(a) == "" })
		if len(answers) == 0 {
			continue
		}
		if b.Len() > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString("Question: " + q.Question)
		for _, o := range q.Options {
			if slices.Contains(answers, o.Label) {
				b.WriteString("\n" + o.Label + ": " + o.Description)
			}
		}
		b.WriteString("\nAnswer: " + strings.Join(answers, "\n"))
	}

	return b.String()
}

// reviewedAsk puts the auto-reviewer in front of the session's ask, as
// Codex's auto_review does: allow runs the action, deny refuses it with the
// reviewer's reason, and ask_user (the circuit breaker is open) leaves it to
// PermissionRequest hooks and the user. In Auto mode the reviewer decides
// alone, also when approvals_reviewer is user: ask_user declines with its
// reason, as Codex's "Approve for me" never asks. Without auto-review and
// outside Auto mode, the session's ask answers.
func (w *wiring) reviewedAsk(sw *switcher, req core.Request) approval.Ask {
	rv := review.New(sw.directKind(kindReview), w.e.cfg.Review)
	t := w.e.transcript(req.SessionID)
	unset := t.setOnUser(rv.Reset)
	w.closers = append(w.closers, closer{close: func() error { unset(); return nil }})
	next, emit, modes, always := w.ask, w.emit, w.mode, w.e.cfg.AutoReview
	// The reviewer's commands are set up at its first review.
	run := sync.OnceValue(func() reviewTools { return w.reviewCommands(req) })

	return func(ctx context.Context, p approval.Prompt) approval.Answer {
		mode := modes.get()
		alone := mode.ReviewerDecides()
		desktop := desktopReview(p.ComputerUse)
		if desktop.declines(alone) {
			return approval.Decline
		}
		if !alone && !always {
			return askNext(ctx, next, p)
		}
		transcript, conv, current := t.view(ctx)
		start := time.Now()
		if emit != nil {
			emit(engine.AutoReviewing{At: start, Command: p.Command})
		}
		v, err := rv.Review(ctx, reviewRequest(transcript, conv, req, p, mode, run()))
		if err != nil {
			v = review.Verdict{Outcome: "error", Reason: err.Error()}
		}
		v, settled := desktop.settle(ctx, v, current())
		if emit != nil {
			emit(engine.AutoReviewed{
				At: time.Now(), Command: p.Command, Outcome: string(v.Outcome), Risk: string(v.Risk), Reason: v.Reason,
				Duration: time.Since(start), Delta: v.Delta, Forked: v.Forked, Commands: v.Commands,
				InputTokens: v.Usage.InputTokens, CachedInputTokens: v.Usage.CachedInputTokens, OutputTokens: v.Usage.OutputTokens,
			})
		}
		if err != nil {
			return approval.Decline
		}
		if settled != "" {
			return settled
		}
		switch v.Outcome {
		case review.Allow:
			return approval.Approve
		case review.Deny:
			return approval.DeclineBecause("the auto-reviewer denied this (" + string(v.Risk) + " risk): " + v.Reason + ". Do not retry it; tell the user if it is needed.")
		case review.AskUser:
		}
		if alone {
			return approval.DeclineBecause("in auto mode the auto-reviewer decides, and it did not allow this: " + v.Reason + ". Do not retry it; tell the user if it is needed.")
		}

		return askNext(ctx, next, p)
	}
}

// askNext asks the session, or declines when no user can answer.
func askNext(ctx context.Context, next approval.Ask, p approval.Prompt) approval.Answer {
	if next == nil {
		return approval.DeclineBecause("the auto-reviewer left this to the user, and no user can approve it in this headless run.")
	}

	return next(ctx, p)
}

// reviewRequest is what the reviewer judges: the action with the
// session's transcript, in the session's review conversation (view).
func reviewRequest(transcript review.Transcript, conv *review.Conversation, req core.Request, p approval.Prompt, mode approval.Mode, tools reviewTools) review.Request {
	action := review.Action{Tool: "Bash", Command: p.Command, Cwd: p.Cwd, Justification: p.Justification}
	if mode != "" {
		action.SandboxMode = string(mode.Sandbox())
	}
	if name, args, _ := strings.Cut(p.Command, " "); strings.HasPrefix(name, "mcp__") {
		action.Tool, action.Command = name, args
	}
	if p.Tool != "" {
		action.Tool, action.Command = p.Tool, string(p.Input)
	}
	if p.Escalation {
		action.SandboxPermissions = permEscalated
	}

	out := review.Request{Action: action, Transcript: transcript, SessionID: req.SessionID, Conversation: conv, Run: tools.run}
	desktopReview(p.ComputerUse).mark(&out, p.Escalation, tools.read)

	return out
}
