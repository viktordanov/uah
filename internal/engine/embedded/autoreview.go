package embedded

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json/v2"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/viktordanov/uah-core/harness/inbox"
	"github.com/viktordanov/uah-core/harness/llm"
	coresession "github.com/viktordanov/uah-core/harness/session"
	"github.com/viktordanov/uah-core/harness/sessionstore"

	"github.com/viktordanov/uah-core/run/core"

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

// transcript is what the auto-reviewer sees of a session: the latest turn
// request the session sent, with its response (seen). Its user messages
// and answers to the agent's questions are trusted; its tool calls and
// their short results, without output, are not. A /clear, a compaction
// or a rewind changes the next request, so the view follows what the main
// agent knows with no hook of its own: what the request no longer holds,
// the reviewer no longer sees, and input a clear keeps is in it.
//
// The request's user-role messages are not all the user's: a compaction
// summary, a report or a note is uah's. A message is the user's only when
// the session store recorded its exact text as an external input
// (record), which the coordinator does before the input can reach a
// request; the words count as the observer's filters leave them. Text the
// store never classified is left out.
//
// It also holds the session's review conversation, which continues across
// the session's runs while the view only grows (Base).
type transcript struct {
	mu     sync.Mutex
	limits review.Limits
	// users maps the digest of each external input's text to the user's
	// own words in it, for the inputs that hold any.
	users map[[sha256.Size]byte]string
	// answers are the user's answers to the agent's questions and details
	// the calls' short results, by call ID.
	answers, details map[string]string
	// view is the latest request's entries; chain is the digest of all of
	// their identities, count how many there were.
	view  review.Transcript
	chain [sha256.Size]byte
	count int
	// onUser closes the run's reviewer's circuit breaker at a new user turn;
	// onUserRun is which run set it (setOnUser).
	onUser    func()
	onUserRun uint64

	conv review.Conversation
}

func newTranscript(limits review.Limits) *transcript {
	return &transcript{limits: limits}
}

// record classifies each external input the session store records
// (a store observer).
func (t *transcript) record(_ coresession.ID, item sessionstore.Item) {
	in, ok := item.Data.(inbox.Input)
	if !ok || in.Kind != inbox.InputExternal {
		return
	}
	var text string
	if json.Unmarshal(in.Payload, &text) != nil {
		return
	}
	t.input(string(in.ID), text)
}

// input classifies an external input: the user's own words in text, if
// any, as a request will carry text.
func (t *transcript) input(id, text string) {
	words := userWords(id, text)
	if words == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.users == nil {
		t.users = map[[sha256.Size]byte]string{}
	}
	t.users[sha256.Sum256([]byte(text))] = words
}

// userWords is the user's own words in an external input, "" when it
// holds none.
func userWords(id, text string) string {
	words := session.UserText(id, text)
	if words == "" {
		return ""
	}
	if contextprep.IsPrepared(words) {
		return "" // uah's, not the user's, in a session from before the developer role
	}
	if kind, _ := goal.Parse(words); kind != goal.KindNone && kind != goal.KindUser {
		return "" // the goal's continuation or steering, uah's; the user's goal change stays
	}
	// The user's words without the MCP resources the message names,
	// which a server wrote, and without any attached report.
	return mcp.WithoutResources(strings.Clone(words))
}

func (t *transcript) observe(e core.Event) {
	t.mu.Lock()
	defer t.mu.Unlock()
	switch v := e.(type) {
	case core.UserMessage:
		if t.onUser != nil && userWords(v.ID, v.Text) != "" {
			t.onUser()
		}
	case engine.QuestionsAnswered:
		// The user's own words, as Codex keeps request_user_input answers
		// for its guardian (VerifiedAnswer).
		if text := answeredText(v); text != "" {
			setKey(&t.answers, v.CallID, text)
		}
	case core.ToolFinished:
		setKey(&t.details, v.CallID, v.Detail)
	}
}

func setKey(m *map[string]string, key, value string) {
	if *m == nil {
		*m = map[string]string{}
	}
	(*m)[key] = value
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

// seen makes the turn request the session sent, and its response, the
// view. A response is seen before the session stores it, so before any of
// its calls is decided.
func (t *transcript) seen(req llm.Request, resp llm.Response) {
	t.mu.Lock()
	defer t.mu.Unlock()
	prev, prevCount := t.chain, t.count
	var (
		chain   [sha256.Size]byte
		entries []review.Entry
		first   *review.Entry
		firstAt int
		same    = prevCount == 0
		names   = map[string]string{}
		calls   = map[string]bool{}
	)
	add := func(e review.Entry, identity ...string) {
		h := sha256.New()
		h.Write(chain[:])
		h.Write([]byte{byte(len(e.Kind))})
		h.Write([]byte(e.Kind))
		for _, s := range identity {
			h.Write([]byte(strconv.Itoa(len(s)) + ":" + s))
		}
		h.Sum(chain[:0])
		if first == nil && e.Kind == review.EntryUser {
			b := e.Bounded(t.limits)
			first, firstAt = &b, len(entries)
		}
		entries = append(entries, e)
		if len(entries) == prevCount && chain == prev {
			same = true
		}
	}
	for _, items := range [][]llm.Item{req.Input, resp.Output} {
		for _, item := range items {
			switch v := item.Data.(type) {
			case llm.Message:
				if item.Type != llm.ItemMessage || v.Role != llm.RoleUser {
					continue
				}
				if words, ok := t.users[sha256.Sum256([]byte(v.Text))]; ok {
					add(review.Entry{Kind: review.EntryUser, Text: words}, words)
				}
			case llm.ToolCall:
				if item.Type != llm.ItemToolCall {
					continue
				}
				names[v.CallID], calls[v.CallID] = v.Name, true
				add(review.Entry{Kind: review.EntryCall, Tool: v.Name, Text: v.Arguments}, v.CallID, v.Name, v.Arguments)
			case llm.ToolResult:
				if item.Type != llm.ItemToolResult {
					continue
				}
				calls[v.CallID] = true
				if answer := t.answers[v.CallID]; answer != "" {
					add(review.Entry{Kind: review.EntryUser, Text: answer}, "answer", v.CallID)
				}
				add(review.Entry{Kind: review.EntryResult, Tool: names[v.CallID], Text: cmp.Or(t.details[v.CallID], "done")}, v.CallID)
			}
		}
	}
	// Keep the calls the view can still show.
	maps.DeleteFunc(t.answers, func(id, _ string) bool { return !calls[id] })
	maps.DeleteFunc(t.details, func(id, _ string) bool { return !calls[id] })
	start := max(0, len(entries)-keepEntries)
	kept := entries[start:]
	for i := range kept {
		kept[i] = kept[i].Bounded(t.limits)
	}
	view := review.Transcript{Entries: slices.Clone(kept), Start: start, Base: t.view.Base}
	if first != nil && firstAt < start {
		view.First, view.FirstAt = first, firstAt
	}
	if !same {
		view.Base++ // not the previous view and more: a review starts anew
	}
	t.view, t.chain, t.count = view, chain, len(entries)
}

func (t *transcript) snapshot() review.Transcript {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := t.view
	out.Entries = slices.Clone(out.Entries)
	if out.First != nil {
		first := *out.First
		out.First = &first
	}

	return out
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
		start := time.Now()
		if emit != nil {
			emit(engine.AutoReviewing{At: start, Command: p.Command})
		}
		request := reviewRequest(t, req, p, mode, run())
		// The breaker counts the settled outcome, not the model's.
		var settled approval.Answer
		request.Settle = func(ctx context.Context, v review.Verdict) review.Verdict {
			v, settled = desktop.settle(ctx, v)

			return v
		}
		v, err := rv.Review(ctx, request)
		if err != nil {
			v, settled = review.Verdict{Outcome: "error", Reason: err.Error()}, ""
		}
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
		// A review that failed after settling (its deadline passed) is a
		// deny, whatever the settlement said.
		if settled != "" && !v.Failed {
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
// session's transcript, in the session's review conversation.
func reviewRequest(t *transcript, req core.Request, p approval.Prompt, mode approval.Mode, tools reviewTools) review.Request {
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

	out := review.Request{Action: action, Transcript: t.snapshot(), SessionID: req.SessionID, Conversation: &t.conv, Run: tools.run}
	desktopReview(p.ComputerUse).mark(&out, p.Escalation, tools.read)

	return out
}
