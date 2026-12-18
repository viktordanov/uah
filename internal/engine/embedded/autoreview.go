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

	"github.com/viktordanov/uah-core/harness/inbox"
	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah-core/harness/operation"
	coresession "github.com/viktordanov/uah-core/harness/session"
	"github.com/viktordanov/uah-core/harness/sessionstore"
	"github.com/viktordanov/uah-core/harness/sessionstore/localfile"

	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/contextprep"
	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/goal"
	"github.com/viktordanov/uah/internal/images"
	"github.com/viktordanov/uah/internal/mcp"
	"github.com/viktordanov/uah/internal/review"
	"github.com/viktordanov/uah/internal/session"
)

// keepEntries is how many of the session's latest transcript entries the
// auto-reviewer may see, besides the first user message; the reviewer
// trims them to its own budget.
const keepEntries = 200

// keepInputs is how many of the session's latest external inputs the
// transcript classifies; an older one left in a request is left out.
const keepInputs = 2000

// keepPending is how many requests sent and not yet stored the transcript
// holds; keepAnswers how many verified answers.
const (
	keepPending = 16
	keepAnswers = 500
)

// keepCalls is how many call IDs the transcript remembers seeing, and how
// many reused ones (transcript.reused).
const keepCalls = 10000

// transcript is what the auto-reviewer sees of a session: the latest turn
// request the session sent, with its response, once the session stores
// that response (record), so before any of its calls is decided, and never
// a response the coordinator dropped, such as one a steer superseded. Its
// user messages and answers to the agent's questions are trusted; its tool
// calls and their short results, without output, are not. A /clear, a
// compaction or a rewind changes the next request, so the view follows
// what the main agent knows with no hook of its own: what the request no
// longer holds, the reviewer no longer sees, and input a clear keeps is in
// it.
//
// The request's user-role messages are not all the user's: a compaction
// summary, a report, a hook's reason or a note is uah's. The store records
// every external input, in order, before a request can carry it (record),
// with the user's words in it when there are any. A request's message is
// the latest recorded input with its text: n messages with one text are
// the last n inputs with it, so an older user message never vouches for
// newer text of uah's. A message no recorded input explains is left out.
// The answers to the agent's questions are the user's when the store
// recorded the question's completed job (the questions the user saw, after
// any hook's change, and the answers): a request_user_input result in the
// request counts only with that call ID and that exact text, matched to
// the jobs as messages are to inputs. A compaction's note of a result
// whose call it covered is uah's, as the summary is. Only what the store
// recorded before the request was sent counts.
//
// It also holds the session's review conversation, which continues across
// the session's runs while the view only grows (Base).
type transcript struct {
	mu     sync.Mutex
	limits review.Limits
	// inputs are the session's latest external inputs, oldest first;
	// lastSeq is the store sequence of the last one recorded.
	inputs  []recordedInput
	lastSeq sessionstore.Sequence
	// observed is the last store sequence the transcript saw.
	observed sessionstore.Sequence
	// asked are the question jobs the transcript saw submitted, kept after
	// they complete so a rewind of the completion alone keeps them; askedOrder
	// bounds them.
	asked      map[operation.ID]bool
	askedOrder []operation.ID
	// pending are the turn requests sent whose responses the session has
	// not stored yet, oldest first; runs counts the runs that sent them.
	pending []sentRequest
	runs    uint64
	// answers are the verified answers to the agent's questions, by the
	// digest of the result that carries them, each key's oldest first;
	// answerOrder is their keys in the order recorded, one per answer.
	answers     map[[sha256.Size]byte][]recordedAnswer
	answerOrder [][sha256.Size]byte
	// calls are the call IDs the transcript saw, in a request's input or
	// a stored response's output, with the tool (the question tool once
	// any call with the ID was a question); reused are those more than one
	// call had, so a result under one may be any of them and verifies no
	// answer. A rewind, a clear or a reopen forgets neither: an ID once
	// reused stays so. callOrder and reusedOrder bound them, and an ID
	// either forgets loses its answers, so none outlives its provenance.
	calls       map[string]string
	callOrder   []string
	reused      map[string]bool
	reusedOrder []string
	// details are the calls' short results, by call ID.
	details map[string]string
	// viewSeq is the store sequence of the request the view is from.
	viewSeq sessionstore.Sequence
	// view is the latest stored request's entries; chain is the digest of
	// all of their identities, count how many there were.
	view  review.Transcript
	chain [sha256.Size]byte
	count int
	// onUser closes the run's reviewer's circuit breaker at a new user turn;
	// onUserRun is which run set it (setOnUser).
	onUser    func()
	onUserRun uint64

	conv review.Conversation
}

// recordedInput is an external input as a request carries it: the
// digests of its text, also without the pasted images' tags the request
// loses (withImages), and the user's words in it, if any.
type recordedInput struct {
	id         string
	seq        sessionstore.Sequence
	text, bare [sha256.Size]byte
	user       *review.Entry
}

// recordedAnswer is an answered question's text for the reviewer, and the
// store sequence of its job's status.
type recordedAnswer struct {
	seq    sessionstore.Sequence
	text   string
	callID string
}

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

// record follows the session store (a store observer): it records each
// external input and each answered question, and makes a stored
// response's request the view.
func (t *transcript) record(_ coresession.ID, item sessionstore.Item) {
	t.mu.Lock()
	t.observed = max(t.observed, item.Sequence)
	t.mu.Unlock()
	switch v := item.Data.(type) {
	case inbox.Input:
		if v.Kind != inbox.InputExternal {
			return
		}
		var text string
		if json.Unmarshal(v.Payload, &text) != nil {
			return
		}
		t.input(item.Sequence, string(v.ID), text)
	case sessionstore.ToolCallStatus:
		t.answered(item.Sequence, v)
	case sessionstore.ModelResponse:
		t.stored(v.TurnID, v.Response)
	}
}

// seed forgets what a rewind hid, also one another process made, and
// records the inputs and answers among items (the run's first inputs) that
// the transcript has not recorded yet, without those a rewind hid.
func (t *transcript) seed(items []sessionstore.Item, hides func(uint64) bool) {
	t.mu.Lock()
	t.pruneLocked(hides)
	last := t.lastSeq
	t.mu.Unlock()
	for _, it := range items {
		if it.Sequence <= last || hides(uint64(it.Sequence)) {
			continue
		}
		switch it.Data.(type) {
		case inbox.Input, sessionstore.ToolCallStatus:
			t.record("", it)
		}
	}
}

// resume starts a run whose store held items up to opened: when the
// transcript did not see all of them (the session was reopened, another
// process ran it, or a run failed to start after storing its inputs), it
// cannot tell whose the unseen inputs are, so it forgets every input and
// answer, and no earlier message is the user's.
func (t *transcript) resume(opened sessionstore.Sequence) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.observed != opened {
		t.inputs, t.answers, t.answerOrder, t.asked, t.askedOrder = nil, nil, nil, nil, nil
	}
	t.observed, t.lastSeq = opened, opened
}

// pruneLocked forgets the inputs and answers a rewind hid.
func (t *transcript) pruneLocked(hides func(uint64) bool) {
	hidden := func(seq sessionstore.Sequence) bool { return seq != 0 && hides(uint64(seq)) }
	t.inputs = slices.DeleteFunc(t.inputs, func(in recordedInput) bool { return hidden(in.seq) })
	for key, as := range t.answers {
		if as = slices.DeleteFunc(as, func(a recordedAnswer) bool { return hidden(a.seq) }); len(as) == 0 {
			delete(t.answers, key)
		} else {
			t.answers[key] = as
		}
	}
	type occurrence struct {
		seq sessionstore.Sequence
		key [sha256.Size]byte
	}
	var order []occurrence
	for key, as := range t.answers {
		for _, a := range as {
			order = append(order, occurrence{a.seq, key})
		}
	}
	slices.SortStableFunc(order, func(a, b occurrence) int { return cmp.Compare(a.seq, b.seq) })
	t.answerOrder = t.answerOrder[:0]
	for _, o := range order {
		t.answerOrder = append(t.answerOrder, o.key)
	}
}

// answered records the answers of a completed request_user_input job,
// keyed by the result the request carries.
//
// Only a job the transcript saw submitted counts: one restored from before
// a reopen completes from a plan the user answered then, whose provenance
// the transcript cannot tell.
func (t *transcript) answered(seq sessionstore.Sequence, status sessionstore.ToolCallStatus) {
	for _, op := range status.Operations {
		if op.Type != operation.TypeRemoteJob {
			continue
		}
		state, err := operation.DecodeRemoteJobState(op)
		if err != nil || state.Plan.Type != engine.QuestionPlanType {
			continue
		}
		if op.Status != operation.StatusCompleted {
			t.mu.Lock()
			if t.asked == nil {
				t.asked = map[operation.ID]bool{}
			}
			if !t.asked[op.ID] {
				t.asked[op.ID] = true
				t.askedOrder = append(t.askedOrder, op.ID)
				if drop := len(t.askedOrder) - keepAnswers; drop > 0 {
					for _, id := range t.askedOrder[:drop] {
						delete(t.asked, id)
					}
					t.askedOrder = slices.Delete(t.askedOrder, 0, drop)
				}
			}
			t.mu.Unlock()

			continue
		}
		t.mu.Lock()
		asked := t.asked[op.ID]
		t.mu.Unlock()
		if !asked || state.ResultTruncated {
			continue // not submitted in this lifetime, or a truncated result that may not hold every answer
		}
		var plan engine.QuestionPlan
		if json.Unmarshal(state.Plan.Data, &plan) != nil {
			continue
		}
		text := answeredText(engine.QuestionsAnswered{Questions: plan.Questions, Answers: plan.Answers})
		if text == "" {
			continue
		}
		text = review.Entry{Kind: review.EntryUser, Text: text}.Bounded(t.limits).Text
		result := llm.ToolResult{CallID: status.CallID, Output: []llm.ToolResultOutput{{Kind: llm.ToolResultText, Value: state.TerminalResult}}}
		t.mu.Lock()
		if seq == 0 || seq > t.lastSeq {
			t.lastSeq = max(t.lastSeq, seq)
			t.answerLocked(resultKey(result), recordedAnswer{seq: seq, text: text, callID: status.CallID})
		}
		t.mu.Unlock()
	}
}

func (t *transcript) answerLocked(key [sha256.Size]byte, a recordedAnswer) {
	if t.answers == nil {
		t.answers = map[[sha256.Size]byte][]recordedAnswer{}
	}
	t.answers[key] = append(t.answers[key], a)
	t.answerOrder = append(t.answerOrder, key)
	if drop := len(t.answerOrder) - keepAnswers; drop > 0 {
		for _, k := range t.answerOrder[:drop] {
			if as := t.answers[k]; len(as) > 1 {
				t.answers[k] = as[1:]
			} else {
				delete(t.answers, k)
			}
		}
		t.answerOrder = slices.Delete(t.answerOrder, 0, drop)
	}
}

// latest is which of n recorded things, oldest first, the j-th of k
// occurrences in a request is: the last k, in order; negative when fewer
// than k were recorded and it is one of the older occurrences.
func latest(n, k, j int) int {
	return n - k + j
}

// resultKey is the digest of a result as a request carries it: its call
// ID and its one text output; zero for any other result.
func resultKey(r llm.ToolResult) [sha256.Size]byte {
	if len(r.Output) != 1 || r.Output[0].Kind != llm.ToolResultText {
		return [sha256.Size]byte{}
	}

	return sha256.Sum256([]byte(r.CallID + "\x00" + r.Output[0].Value))
}

// input records an external input.
func (t *transcript) input(seq sessionstore.Sequence, id, text string) {
	in := recordedInput{id: id, seq: seq, text: sha256.Sum256([]byte(text))}
	bare, _ := images.Split(text)
	in.bare = sha256.Sum256([]byte(bare))
	if words, _ := images.Split(userWords(id, text)); words != "" {
		e := review.Entry{Kind: review.EntryUser, Text: words}.Bounded(t.limits)
		in.user = &e
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if seq != 0 && seq <= t.lastSeq {
		return // seeded already
	}
	t.lastSeq = max(t.lastSeq, seq)
	t.inputs = append(t.inputs, in)
	if drop := len(t.inputs) - keepInputs; drop > 0 {
		t.inputs = slices.Delete(t.inputs, 0, drop)
	}
}

// rewound forgets the inputs and answers a rewind dropped, the store
// sequences from to to, so a later message with the same text as a dropped
// input is not taken for it.
func (t *transcript) rewound(from, to uint64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.pruneLocked(func(seq uint64) bool { return seq >= from && seq <= to })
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
		t.callsLocked(req.Input, false)
		if !closed && ctx.Err() == nil && cursor.Sequence >= t.viewSeq {
			t.viewLocked(req.Input, nil, cursor.Sequence)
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
	t.callsLocked(p.input, false)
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
	t.callsLocked(resp.Output, true)
	for i := len(t.pending) - 1; i >= 0; i-- {
		p := t.pending[i]
		if turn != "" && p.turn != "" {
			if p.turn != turn || !sameResponse(p.id, p.output, resp) {
				continue
			}
		} else if !sameResponse(p.id, p.output, resp) {
			continue
		}
		t.viewLocked(p.input, p.output, p.seq)
		t.viewSeq = max(t.viewSeq, p.seq)
		t.pending = nil

		return
	}
	if slices.ContainsFunc(resp.Output, func(it llm.Item) bool { return it.Type == llm.ItemToolCall }) {
		t.viewLocked(nil, nil, 0)
		t.pending = nil
	}
}

// callsLocked notes the calls among items: one whose ID two of them have,
// or, when they are new (a stored response's output), one whose ID the
// transcript saw before, is reused.
func (t *transcript) callsLocked(items []llm.Item, fresh bool) {
	here := map[string]bool{}
	for _, item := range items {
		v, ok := item.Data.(llm.ToolCall)
		if !ok || item.Type != llm.ItemToolCall {
			continue
		}
		name, known := t.calls[v.CallID]
		if here[v.CallID] || (fresh && known) {
			t.reuseLocked(v.CallID)
		}
		here[v.CallID] = true
		if name != engine.QuestionToolName {
			if t.calls == nil {
				t.calls = map[string]string{}
			}
			t.calls[v.CallID] = v.Name
		}
		if !known {
			t.callOrder = append(t.callOrder, v.CallID)
			if drop := len(t.callOrder) - keepCalls; drop > 0 {
				for _, id := range t.callOrder[:drop] {
					delete(t.calls, id)
					t.forgetAnswersLocked(id)
				}
				t.callOrder = slices.Delete(t.callOrder, 0, drop)
			}
		}
	}
}

func (t *transcript) reuseLocked(id string) {
	if t.reused[id] {
		return
	}
	if t.reused == nil {
		t.reused = map[string]bool{}
	}
	t.reused[id] = true
	t.reusedOrder = append(t.reusedOrder, id)
	if drop := len(t.reusedOrder) - keepCalls; drop > 0 {
		for _, old := range t.reusedOrder[:drop] {
			delete(t.reused, old)
			t.forgetAnswersLocked(old)
		}
		t.reusedOrder = slices.Delete(t.reusedOrder, 0, drop)
	}
}

// forgetAnswersLocked drops the answers recorded under callID.
func (t *transcript) forgetAnswersLocked(callID string) {
	dropped := map[[sha256.Size]byte]bool{}
	for k, as := range t.answers {
		if as[0].callID == callID {
			dropped[k] = true
			delete(t.answers, k)
		}
	}
	if len(dropped) > 0 {
		t.answerOrder = slices.DeleteFunc(t.answerOrder, func(k [sha256.Size]byte) bool { return dropped[k] })
	}
}

// sameResponse reports whether resp is the response with id and output.
func sameResponse(id string, output []llm.Item, resp llm.Response) bool {
	if id != resp.ID || len(output) != len(resp.Output) {
		return false
	}

	return len(output) == 0 || &output[0] == &resp.Output[0] || reflect.DeepEqual(output, resp.Output)
}

// viewLocked makes the request's input and output the view, with what the
// store recorded up to seq (0: all of it).
func (t *transcript) viewLocked(input, output []llm.Item, seq sessionstore.Sequence) {
	prev, prevCount := t.chain, t.count
	var (
		chain   [sha256.Size]byte
		entries []review.Entry
		first   *review.Entry
		firstAt int
		same    = prevCount == 0
		calls   = map[string]llm.ToolCall{}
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
		entries = append(entries, e)
		if len(entries) == prevCount && chain == prev {
			same = true
		}
	}
	items := slices.Concat(input, output)
	users := t.usersLocked(input, seq)
	answers := t.answersLocked(items, len(input), seq)
	for i, item := range items {
		switch v := item.Data.(type) {
		case llm.Message:
			if e := users[i]; e != nil {
				add(*e, e.Text)
			} else if e, ok := t.orphanAnswerLocked(v); ok {
				add(e, "orphan", e.Text)
			}
		case llm.ToolCall:
			if item.Type != llm.ItemToolCall {
				continue
			}
			calls[v.CallID] = v
			add(review.Entry{Kind: review.EntryCall, Tool: v.Name, Text: v.Arguments}, v.CallID, v.Name, v.Arguments)
		case llm.ToolResult:
			if item.Type != llm.ItemToolResult {
				continue
			}
			for _, e := range t.resultEntriesLocked(v, calls[v.CallID].Name, answers[i]) {
				add(e.Entry, e.identity...)
			}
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
	if !same {
		view.Base++ // not the previous view and more: a review starts anew
	}
	t.view, t.chain, t.count = view, chain, len(entries)
}

// usersLocked are the user's entries of the input's user-role messages,
// by index: each message is the latest recorded input with its text, n
// messages with one text the last n inputs with it, of those recorded up
// to seq (0: all).
func (t *transcript) usersLocked(input []llm.Item, seq sessionstore.Sequence) map[int]*review.Entry {
	at := map[[sha256.Size]byte][]int{} // the input indexes of each text
	for i, item := range input {
		// A message uah wrote (llm.Message.Origin: a compaction's summary,
		// note or ledger, a heartbeat) is never an input, so it does not
		// take one's place in the matching, whatever its words.
		if m, ok := item.Data.(llm.Message); ok && item.Type == llm.ItemMessage && m.Role == llm.RoleUser && m.Origin == "" {
			d := sha256.Sum256([]byte(m.Text))
			at[d] = append(at[d], i)
		}
	}
	if len(at) == 0 {
		return nil
	}
	recorded := map[[sha256.Size]byte][]*review.Entry{} // oldest first; nil for uah's
	for _, in := range t.inputs {
		if seq != 0 && in.seq > seq {
			continue // recorded after the request was sent
		}
		recorded[in.text] = append(recorded[in.text], in.user)
		if in.bare != in.text {
			recorded[in.bare] = append(recorded[in.bare], in.user)
		}
	}
	users := map[int]*review.Entry{}
	for d, indexes := range at {
		ins := recorded[d]
		for j, i := range indexes {
			if k := latest(len(ins), len(indexes), j); k >= 0 && ins[k] != nil {
				users[i] = ins[k]
			}
		}
	}

	return users
}

// answersLocked are the verified answers the items' request_user_input
// results carry, by index: each is the latest answer recorded up to seq
// (0: all) with its text, n with one text the last n answers with it.
// Results count only in the request's input, the first inputLen items, and
// only when no other call there has their ID and no other call the
// transcript saw ever had it (reused).
func (t *transcript) answersLocked(items []llm.Item, inputLen int, seq sessionstore.Sequence) map[int]string {
	if len(t.answers) == 0 {
		return nil
	}
	at := map[[sha256.Size]byte][]int{}
	names := map[string]string{} // each call ID's latest call's tool
	calls := map[string]int{}    // how many calls of the request's input have each ID
	for _, item := range items[:inputLen] {
		if v, ok := item.Data.(llm.ToolCall); ok && item.Type == llm.ItemToolCall {
			calls[v.CallID]++
		}
	}
	for i, item := range items {
		switch v := item.Data.(type) {
		case llm.ToolCall:
			if item.Type == llm.ItemToolCall {
				names[v.CallID] = v.Name
			}
		case llm.ToolResult:
			// A result whose call ID more than one call has may not be the
			// question's: it verifies nothing.
			if i < inputLen && item.Type == llm.ItemToolResult && names[v.CallID] == engine.QuestionToolName && calls[v.CallID] == 1 && !t.reused[v.CallID] {
				d := resultKey(v)
				at[d] = append(at[d], i)
			}
		}
	}
	answers := map[int]string{}
	for d, indexes := range at {
		recorded := slices.DeleteFunc(slices.Clone(t.answers[d]), func(a recordedAnswer) bool { return seq != 0 && a.seq > seq })
		for j, i := range indexes {
			if k := latest(len(recorded), len(indexes), j); k >= 0 {
				answers[i] = recorded[k].text
			}
		}
	}

	return answers
}

// identified is an entry with its identity in the view's chain.
type identified struct {
	review.Entry

	identity []string
}

// resultEntriesLocked are a result's entries: the verified answer it
// carries, if any, then the result. An answer the transcript cannot verify
// is still what the main agent reads: the reviewer gets it as the
// question's result, untrusted, so a restriction in it is not lost, and an
// approval in it authorizes nothing.
func (t *transcript) resultEntriesLocked(r llm.ToolResult, tool, answer string) []identified {
	if answer != "" {
		return []identified{
			{review.Entry{Kind: review.EntryUser, Text: answer}, []string{"answer", r.CallID, answer}},
			{review.Entry{Kind: review.EntryResult, Tool: tool, Text: cmp.Or(t.details[r.CallID], "done")}, []string{r.CallID}},
		}
	}
	if text := resultText(r); tool == engine.QuestionToolName && text != "" {
		return []identified{{review.Entry{Kind: review.EntryResult, Tool: tool, Text: text}, []string{r.CallID, text}}}
	}

	return []identified{{review.Entry{Kind: review.EntryResult, Tool: tool, Text: cmp.Or(t.details[r.CallID], "done")}, []string{r.CallID}}}
}

// orphanAnswerLocked is a compaction's note of a question's result whose
// call the summary covers, as that question's untrusted result: a
// restriction in the answer still reaches the reviewer.
func (t *transcript) orphanAnswerLocked(m llm.Message) (review.Entry, bool) {
	id, output, ok := compaction.OrphanResult(m)
	if !ok || t.calls[id] != engine.QuestionToolName || output == "" {
		return review.Entry{}, false
	}

	return review.Entry{Kind: review.EntryResult, Tool: engine.QuestionToolName, Text: output}, true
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
