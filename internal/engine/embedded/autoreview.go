package embedded

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json/v2"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/viktordanov/uah-core/harness/llm"
	coresession "github.com/viktordanov/uah-core/harness/session"
	"github.com/viktordanov/uah-core/harness/sessionstore"
	"github.com/viktordanov/uah-core/harness/sessionstore/localfile"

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

// keepPending is how many requests sent and not yet stored the transcript
// holds.
const keepPending = 16

// transcript is what the auto-reviewer sees of a session: the latest turn
// request the session sent, with its response, once the session stores
// that response (record), so before any of its calls is decided, and never
// a response the coordinator dropped, such as one a steer superseded. A
// /clear, a compaction or a rewind changes the next request, so the view
// follows what the main agent knows with no hook of its own: what the
// request no longer holds, the reviewer no longer sees, and input a clear
// keeps is in it.
//
// Trust is by stamp alone, never by matching text. A user-role message is
// the user's only in the span its stamp names (session.UserSpan), which
// uah sets only on a message the user submitted, as it stores the input;
// a request_user_input result is the user's answer only when it carries the
// stamp the plan kept when the user answered that very call
// (engine.AnsweredBy). The store keeps the stamps, so a reopened session's
// history has them, and a log from before them has none: nothing in it is
// the user's. Every other user-role message (a compaction's summary, note
// or shortened message, a report, a hook's reason, a heartbeat) and every
// unstamped answer is untrusted context, so a restriction in it still
// reaches the reviewer and an approval in it authorizes nothing.
//
// It also holds the session's review conversation, which continues across
// the session's runs while the view only grows (Base).
type transcript struct {
	mu     sync.Mutex
	limits review.Limits
	// pending are the turn requests sent whose responses the session has
	// not stored yet, oldest first; runs counts the runs that sent them.
	pending []sentRequest
	runs    uint64
	// details are the calls' short results, by call ID.
	details map[string]string
	// viewSeq is the store sequence of the request the view is from: an
	// older request never replaces a newer view.
	viewSeq sessionstore.Sequence
	// source is the request the view is made from, when the view has not
	// been made from it yet: a review reads the view (snapshot), and the
	// run ends (openRun), far less often than a run sends requests, so
	// the entries and their digests are made only then (flushLocked).
	source *viewSource
	// view is the latest stored request's entries; chain is the digest of
	// all of their identities, count how many there were. Base counts the
	// views a review would have to start anew for, among those made.
	view  review.Transcript
	chain [sha256.Size]byte
	count int
	// onUser closes the run's reviewer's circuit breaker at a new user turn;
	// onUserRun is which run set it (setOnUser).
	onUser    func()
	onUserRun uint64

	conv review.Conversation
}

// viewSource is a request's input and its response's output, of which the
// view is to be made; both are empty for an empty view.
type viewSource struct{ input, output []llm.Item }

// sentRequest is a turn request's input, with its response's ID and
// output, the turn it is for ("" when unknown) and the run that sent it.
type sentRequest struct {
	input, output []llm.Item
	id            string
	turn          coresession.TurnID
	// seq is the store's last sequence when the request was sent, 0 when
	// unknown.
	seq sessionstore.Sequence
	run uint64
}

func newTranscript(limits review.Limits) *transcript {
	return &transcript{limits: limits}
}

// record follows the session store (a store observer): a stored model
// response makes its request the view (stored).
func (t *transcript) record(_ coresession.ID, item sessionstore.Item) {
	if v, ok := item.Data.(sessionstore.ModelResponse); ok {
		t.stored(v.TurnID, v.Response)
	}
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
	case core.ToolFinished:
		if t.details == nil {
			t.details = map[string]string{}
		}
		t.details[v.CallID] = v.Detail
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

// openRun returns what a run's switcher calls with each turn request as it
// sends it (sending) and once its response came (seen), and what the run
// calls as it ends: that drops the run's requests still held, and ignores
// any it sends later, so no decoded history outlives the run.
//
// A request's input is the view as soon as it is sent: the main agent
// knows it from then, and a request sent supersedes the one before, whose
// response the session no longer stores. A steer's restriction therefore
// reaches a review that starts while the model reads it.
func (t *transcript) openRun() (sending func(context.Context, llm.Request), seen func(context.Context, llm.Request, llm.Response), end func()) {
	t.mu.Lock()
	t.runs++
	run := t.runs
	t.mu.Unlock()
	closed := false
	sending = func(ctx context.Context, req llm.Request) {
		cursor, _ := ctx.Value(requestCursor{}).(localfile.Cursor)
		t.mu.Lock()
		defer t.mu.Unlock()
		// A request the coordinator already superseded (canceled), or one
		// older than the view, must not replace a newer view.
		if !closed && ctx.Err() == nil && cursor.Sequence >= t.viewSeq {
			t.source = &viewSource{input: req.Input}
			t.viewSeq = cursor.Sequence
		}
	}
	seen = func(ctx context.Context, req llm.Request, resp llm.Response) {
		cursor, _ := ctx.Value(requestCursor{}).(localfile.Cursor)
		t.mu.Lock()
		defer t.mu.Unlock()
		if !closed {
			t.seenLocked(sentRequest{input: req.Input, output: resp.Output, id: resp.ID, turn: cursor.TurnID, seq: cursor.Sequence, run: run})
		}
	}
	end = func() {
		t.mu.Lock()
		defer t.mu.Unlock()
		closed = true
		t.pending = slices.DeleteFunc(t.pending, func(p sentRequest) bool { return p.run == run })
		t.flushLocked() // the view outlives the run; its decoded history must not
	}

	return sending, seen, end
}

// seen holds a turn request the session sent, with its response, until
// the session stores the response.
func (t *transcript) seen(req llm.Request, resp llm.Response) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.seenLocked(sentRequest{input: req.Input, output: resp.Output, id: resp.ID})
}

func (t *transcript) seenLocked(p sentRequest) {
	t.pending = append(t.pending, p)
	if drop := len(t.pending) - keepPending; drop > 0 {
		t.pending = slices.Delete(t.pending, 0, drop)
	}
}

// stored makes the request of a stored response the view, and drops the
// requests held: the latest one sent for the response's turn, else, with
// no turn known, the latest one with that very response. A response with
// no calls that no request was seen for, such as one a desktop hold made
// up, leaves the view; one with calls empties it, so the calls are
// reviewed with no context rather than an earlier one.
func (t *transcript) stored(turn coresession.TurnID, resp llm.Response) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, p := range slices.Backward(t.pending) {
		if turn != "" && p.turn != "" {
			if p.turn != turn || !sameResponse(p.id, p.output, resp) {
				continue
			}
		} else if !sameResponse(p.id, p.output, resp) {
			continue
		}
		t.source = &viewSource{input: p.input, output: p.output}
		t.viewSeq = max(t.viewSeq, p.seq)
		t.pending = nil

		return
	}
	if slices.ContainsFunc(resp.Output, func(it llm.Item) bool { return it.Type == llm.ItemToolCall }) {
		t.source = &viewSource{}
		t.pending = nil
	}
}

// flushLocked makes the view from its source, if it has a newer one. Base
// compares the new view with the last one made, which is the last a
// review could have read: views no review read in between are skipped.
func (t *transcript) flushLocked() {
	if s := t.source; s != nil {
		t.source = nil
		t.viewLocked(s.input, s.output)
	}
}

// sameResponse reports whether resp is the response with id and output.
func sameResponse(id string, output []llm.Item, resp llm.Response) bool {
	if id != resp.ID || len(output) != len(resp.Output) {
		return false
	}

	return len(output) == 0 || &output[0] == &resp.Output[0] || reflect.DeepEqual(output, resp.Output)
}

// itemEntriesLocked is an item's entries, with the calls seen so far by
// ID (a call adds itself). inInput says the item is in the request's
// input, and ids counts the input's calls by ID: a stamped answer counts
// only in the input, beside the one call there with its ID.
func (t *transcript) itemEntriesLocked(item llm.Item, calls map[string]llm.ToolCall, inInput bool, ids callIDs) []identified {
	switch v := item.Data.(type) {
	case llm.Message:
		var out []identified
		for _, e := range messageEntries(v) {
			out = append(out, identified{e, []string{e.Text}})
		}

		return out
	case llm.ToolCall:
		if item.Type != llm.ItemToolCall {
			return nil
		}
		calls[v.CallID] = v

		return []identified{{review.Entry{Kind: review.EntryCall, Tool: v.Name, Text: v.Arguments}, []string{v.CallID, v.Name, v.Arguments}}}
	case llm.ToolResult:
		if item.Type != llm.ItemToolResult {
			return nil
		}

		question := ids.question[v.CallID] || engine.IsAnswerOrigin(v.Origin)

		return t.resultEntriesLocked(v, calls[v.CallID], inInput && ids.count[v.CallID] == 1, question)
	}

	return nil
}

// viewLocked makes the request's input and output the view.
func (t *transcript) viewLocked(input, output []llm.Item) {
	prev, prevCount := t.chain, t.count
	var (
		chain   [sha256.Size]byte
		entries []review.Entry
		first   *review.Entry
		firstAt int
		goal    = -1 // the newest goal entry's number
		same    = prevCount == 0
		calls   = map[string]llm.ToolCall{}
		ids     = callIDs{count: map[string]int{}, question: map[string]bool{}}
	)
	add := func(e review.Entry, identity ...string) {
		h := sha256.New()
		h.Write(chain[:])
		for _, s := range append([]string{string(e.Kind)}, identity...) {
			h.Write([]byte(strconv.Itoa(len(s)) + ":" + s))
		}
		h.Sum(chain[:0])
		if first == nil && e.Kind == review.EntryUser {
			first, firstAt = &e, len(entries)
		}
		if e.Kind == review.EntryGoal {
			goal = len(entries)
		}
		entries = append(entries, e)
		if len(entries) == prevCount && chain == prev {
			same = true
		}
	}
	for i, item := range slices.Concat(input, output) {
		if v, ok := item.Data.(llm.ToolCall); ok && item.Type == llm.ItemToolCall {
			if i < len(input) {
				ids.count[v.CallID]++
			}
			ids.question[v.CallID] = ids.question[v.CallID] || v.Name == engine.QuestionToolName
		}
	}
	for i, item := range slices.Concat(input, output) {
		for _, e := range t.itemEntriesLocked(item, calls, i < len(input), ids) {
			add(e.Entry, e.identity...)
		}
	}
	// Keep the short results the view can still show.
	maps.DeleteFunc(t.details, func(id, _ string) bool { _, ok := calls[id]; return !ok })
	start := max(0, len(entries)-keepEntries)
	kept := entries[start:]
	for i := range kept {
		kept[i] = kept[i].Bounded(t.limits)
	}
	view := review.Transcript{Entries: slices.Clone(kept), Start: start, Base: t.view.Base}
	if first != nil && firstAt < start {
		b := first.Bounded(t.limits)
		view.First, view.FirstAt = &b, firstAt
	}
	if goal >= 0 && goal < start {
		// The objective in force outlives the window, as the task does.
		b := entries[goal].Bounded(t.limits)
		view.Goal, view.GoalAt = &b, goal
	}
	if !same {
		view.Base++ // not the previous view and more: a review starts anew
	}
	t.view, t.chain, t.count = view, chain, len(entries)
}

// messageEntries are a user-role message's entries: the span its stamp
// says the user wrote, then the rest (the MCP resources its mentions
// attached, a report, a hook's context) as context; all of it as context
// when it has no user stamp. The runtime's goal messages (the user's edit
// of the objective during a run, which reaches the agent as a developer
// message, and a continuation turn, stamped goal.Origin) are goal
// entries: the objective whole, so a restriction in it reaches the
// reviewer as soon as the main agent reads it. Other developer messages
// are left out.
func messageEntries(m llm.Message) []review.Entry {
	if m.Role == llm.RoleDeveloper {
		return goalEntries(m.Text)
	}
	if m.Role != llm.RoleUser {
		return nil
	}
	if m.Origin == goal.Origin {
		if out := goalEntries(m.Text); out != nil {
			return out
		}
	}
	span, ok := session.UserSpan(m.Text, m.Origin)
	if !ok {
		if strings.TrimSpace(m.Text) == "" {
			return nil
		}

		return []review.Entry{{Kind: review.EntryContext, Text: m.Text}}
	}
	// The stamp names the user's words exactly: the MCP resources their
	// mentions attached, a report or a hook's context follow it, as context.
	// Each is copied, so a kept entry does not hold the whole message.
	var out []review.Entry
	if strings.TrimSpace(span) != "" {
		out = append(out, review.Entry{Kind: review.EntryUser, Text: strings.Clone(span)})
	}
	if rest := strings.TrimSpace(m.Text[len(span):]); rest != "" {
		out = append(out, review.Entry{Kind: review.EntryContext, Text: strings.Clone(rest)})
	}

	return out
}

// goalEntries is the entry of one of the runtime's goal messages: the
// objective it restates, without the template around it, or the whole
// message when the objective does not read back. A long objective is cut
// in the middle with a marker, as a user message is; either way it is
// untrusted.
func goalEntries(text string) []review.Entry {
	kind, objective := goal.MessageObjective(text)
	label := map[goal.Kind]string{
		goal.KindObjectiveUpdated: "The user edited the goal objective during the run: ",
		goal.KindContinuation:     "The goal continues, objective: ",
		goal.KindBudgetLimit:      "The goal reached its token budget, objective: ",
	}[kind]
	switch {
	case label == "":
		return nil
	case objective == "":
		return []review.Entry{{Kind: review.EntryGoal, Text: strings.Clone(text)}}
	default:
		return []review.Entry{{Kind: review.EntryGoal, Text: label + objective}}
	}
}

// goalResultEntries is the goal entry of a get_goal or update_goal result
// beside its unique call: the objective in force, which the agent reads
// at once, even when the user set it during the run and no goal message
// restates it yet. create_goal's objective is the model's, in its call.
func goalResultEntries(r llm.ToolResult, call llm.ToolCall, unique bool) []identified {
	if !unique || (call.Name != goal.GetToolName && call.Name != goal.UpdateToolName) {
		return nil
	}
	objective := goal.ResultObjective(resultText(r))
	if objective == "" {
		return nil
	}
	text := call.Name + " reported the goal objective: " + objective

	return []identified{{review.Entry{Kind: review.EntryGoal, Text: text}, []string{"goal", r.CallID, text}}}
}

// identified is an entry with its identity in the view's chain.
type identified struct {
	review.Entry

	identity []string
}

// resultEntriesLocked are a result's entries. A request_user_input result
// stamped as the user's answer to that call (unique: the one call in the
// input with its ID) is the user's answers, with the questions the call
// asked, then its short result. Any other question's result (question:
// a call in the request with its ID asked questions, or it carries an
// answer's stamp, also when compaction left only the result) is still what
// the main agent reads: the reviewer gets its text as the result,
// untrusted, so a restriction in it is not lost. Other results are short.
func (t *transcript) resultEntriesLocked(r llm.ToolResult, call llm.ToolCall, unique, question bool) []identified {
	short := identified{review.Entry{Kind: review.EntryResult, Tool: call.Name, Text: cmp.Or(t.details[r.CallID], "done")}, []string{r.CallID}}
	if !question {
		return append(goalResultEntries(r, call, unique), short)
	}
	text := resultText(r)
	if call.Name == engine.QuestionToolName && unique && engine.AnsweredBy(r.Origin, call.Arguments, text) {
		answer := cmp.Or(answersText(call.Arguments, text), text)

		return []identified{{review.Entry{Kind: review.EntryUser, Text: answer}, []string{"answer", r.CallID, answer}}, short}
	}
	if text == "" {
		return []identified{short}
	}

	return []identified{{review.Entry{Kind: review.EntryResult, Tool: engine.QuestionToolName, Text: text}, []string{r.CallID, text}}}
}

// callIDs are the request's calls by ID: how many of the input's have
// each, and whether any call in the request with it asked questions, so a
// question's result shows its text even beside another tool's call with
// its ID.
type callIDs struct {
	count    map[string]int
	question map[string]bool
}

// answersText is a stamped result's answers with the questions its call
// asked, as answeredText words them; "" when either does not decode.
func answersText(arguments, result string) string {
	questions, err := parseQuestions(arguments)
	if err != nil {
		return ""
	}
	var answered struct {
		Answers engine.Answers `json:"answers"`
	}
	if json.Unmarshal([]byte(result), &answered) != nil {
		return ""
	}

	return answeredText(engine.QuestionsAnswered{Questions: questions, Answers: answered.Answers})
}

// resultText is a result's text outputs, one per line.
func resultText(r llm.ToolResult) string {
	var text []string
	for _, o := range r.Output {
		if o.Kind == llm.ToolResultText {
			text = append(text, o.Value)
		}
	}

	return strings.Join(text, "\n")
}

func (t *transcript) snapshot() review.Transcript {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.flushLocked()
	out := t.view
	out.Entries = slices.Clone(out.Entries)
	if out.First != nil {
		first := *out.First
		out.First = &first
	}
	if out.Goal != nil {
		g := *out.Goal
		out.Goal = &g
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
		// The model wrote the question and its options, so each field
		// stays on one line, and every line starts with a fixed prefix:
		// none can pass for a transcript line of its own.
		// Only the first answer names a chosen option, as the client sends
		// it; what follows is the user's note, which must never pick an
		// option's description.
		b.WriteString("Question: " + review.OneLine(q.Question))
		if chosen := e.Answers[q.ID].Answers[0]; chosen != "" {
			for _, o := range q.Options {
				if o.Label == chosen {
					b.WriteString("\nOption: " + review.OneLine(o.Label) + ": " + review.OneLine(o.Description))
				}
			}
		}
		for _, a := range answers {
			b.WriteString("\nAnswer: " + review.OneLine(a))
		}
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
