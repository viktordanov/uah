package embedded

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/viktordanov/uah-core/harness/contextbuilder"
	"github.com/viktordanov/uah-core/harness/coordinator"
	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah-core/harness/operation"
	"github.com/viktordanov/uah-core/harness/session"
	"github.com/viktordanov/uah-core/harness/tool/bash"

	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/mcp"
)

// wakeHold is how long a turn's results wait for its running calls before
// a call still running wakes the model with its output so far: the longest
// wait of Codex's write_stdin on a running command.
const wakeHold = 5 * time.Minute

// waitSlack is how much longer than its timeout a wait is held, for its
// result to come back.
const waitSlack = 30 * time.Second

// Deadline notices have no journal entry. Append them to the live model
// view only: replacing a committed placeholder breaks continuation, and
// including them in the raw history breaks replay of a later /clear.
type progressBuilder struct {
	contextbuilder.Builder

	history  *toolHistory
	deadline bool
	job      operation.ID
	pending  map[marker][]llm.ToolResultOutput
	built    map[marker]deadlineUpdate
	request  *progressRequest
	sent     progressPrefix
}

type deadlineUpdate struct {
	call   int
	output []llm.ToolResultOutput
}

// Positions refer to the projected history before adding any notices.
// A different compaction starts a new prefix, including after /clear.
type progressPrefix struct {
	record  *compaction.Record
	notes   []progressNote
	through int // raw items already answered, including an empty reply
}

type progressNote struct {
	after int
	users int
	item  llm.Item
}

type requestBinder = func(context.Context, session.TurnID) context.Context

func (c *compactor) progressBuilder(builder contextbuilder.Builder, wake *coordinator.WakePolicy, bind requestBinder) (contextbuilder.Builder, requestBinder) {
	if !c.source.desktopBridge {
		return builder, bind
	}
	b := withReplayableProgress(builder, wake, c.history)

	return b, b.bind(bind)
}

func withReplayableProgress(builder contextbuilder.Builder, wake *coordinator.WakePolicy, history *toolHistory) *progressBuilder {
	b := &progressBuilder{
		Builder: builder, history: history, pending: make(map[marker][]llm.ToolResultOutput),
	}
	// The coordinator calls Progress immediately before AddToolResult
	// on its own goroutine. Never guess from command output.
	progressFn := wake.Progress
	wake.Progress = func(ops []operation.Operation) string {
		b.deadline = true
		if len(ops) > 0 {
			b.job = ops[0].ID
		}
		return progressFn(ops)
	}

	return b
}

func (b *progressBuilder) AddToolResult(id string, payload []llm.ToolResultOutput, running bool) {
	// A terminal result and an expired deadline both queue a new input.
	// Let an adapter still waiting for consent yield to that newer request.
	if !running && b.request != nil {
		select {
		case <-b.request.changed:
		default:
			close(b.request.changed)
		}
	}
	if b.deadline {
		b.deadline = false
		b.history.mu.Lock()
		for key, start := range b.history.calls {
			if key.id == id && slices.Contains(start.waiting, b.job) {
				b.pending[start.at] = payload
				break
			}
		}
		b.history.mu.Unlock()
		b.job = ""

		return
	}
	b.Builder.AddToolResult(id, payload, running)
}

// A committed request can still be rebuilt for an effort change or
// canceled by a steer during consent. Only a response consumes progress.
// Deadlines that fired during inference belong to the next request.
func (b *progressBuilder) AddModelResponse(response llm.Response) {
	if b.request != nil && b.request.projected != nil && !b.request.skipped.Load() {
		b.sent = *b.request.projected
		b.sent.through += len(response.Output)
		for at := range b.built {
			delete(b.pending, at)
		}
	}
	b.request = nil
	b.built = nil
	b.Builder.AddModelResponse(response)
}

func (b *progressBuilder) Build() (contextbuilder.Result, error) {
	result, err := b.Builder.Build()
	b.built = nil
	if err != nil || len(b.pending) == 0 {
		return result, err
	}
	pos := positions(result.Request.Input)
	b.built = make(map[marker]deadlineUpdate)
	b.history.mu.Lock()
	for _, start := range b.history.calls {
		at := start.at
		if payload := b.pending[at]; len(payload) != 0 && pos[at].call > 0 {
			b.built[at] = deadlineUpdate{pos[at].call, payload}
		}
	}
	b.history.mu.Unlock()
	// A completion that beat this build supersedes its pending notice.
	for at := range b.pending {
		if _, ok := b.built[at]; !ok {
			delete(b.pending, at)
		}
	}

	return result, nil
}

type progressRequestKey struct{}

type progressRequest struct {
	deadlines     map[marker]deadlineUpdate
	prior         progressPrefix
	projected     *progressPrefix
	routing       *turnTail
	changed       chan struct{}
	skipped       atomic.Bool
	discardedOnly bool
}

func currentProgress(ctx context.Context) *progressRequest {
	request, _ := ctx.Value(progressRequestKey{}).(*progressRequest)

	return request
}

// A terminal result can arrive while a deadline request waits at a turn
// barrier, even if the script has already left consent. The coordinator
// will rebuild for the new input. A user steer still needs an answer.
func (r *progressRequest) superseded(steer bool) bool {
	if r == nil {
		return false
	}
	if !steer && len(r.deadlines) != 0 {
		select {
		case <-r.changed:
			r.skipped.Store(true)
		default:
		}
	}

	return r.skipped.Load()
}

// Bind only positions verified by this build, not text that a command
// could have printed. Each build owns a new map, immutable after binding.
func (b *progressBuilder) bind(next requestBinder) requestBinder {
	return func(ctx context.Context, id session.TurnID) context.Context {
		ctx = next(ctx, id)
		b.request = &progressRequest{deadlines: b.built, prior: b.sent, changed: make(chan struct{})}

		return context.WithValue(ctx, progressRequestKey{}, b.request)
	}
}

// Rebuild from the last answered request on every attempt. Preparing a
// request twice (e.g. a concurrent clear) cannot duplicate a notice.
func (r *progressRequest) project(view, raw []llm.Item, record *compaction.Record, history *toolHistory) []llm.Item {
	if r == nil {
		return view
	}
	prefix := &progressPrefix{record: record, through: len(raw)}
	r.projected = prefix
	// A fresh preparation after a live clear can shorten even the same
	// record's tail. Never splice old positions into a shorter view.
	if prior := r.prior.notes; r.prior.record == record && len(prior) != 0 && prior[len(prior)-1].after <= len(view) {
		prefix.notes = slices.Clone(prior)
	}
	var updates []marker
	for at, update := range r.deadlines {
		if record == nil || update.call > record.Floor {
			updates = append(updates, at)
		}
	}
	r.discardedOnly = len(r.deadlines) != 0 && len(updates) == 0 &&
		!r.hasFreshInput(raw, record, history)
	slices.SortFunc(updates, func(a, b marker) int { return cmp.Compare(r.deadlines[a].call, r.deadlines[b].call) })
	for _, at := range updates {
		item := r.deadlines[at].note(at, raw, record, history)
		prefix.notes = append(prefix.notes, progressNote{after: len(view), item: item})
	}
	if len(prefix.notes) == 0 {
		return view
	}
	out := make([]llm.Item, 0, len(view)+len(prefix.notes))
	start, users := 0, 0
	for i, note := range prefix.notes {
		segment := view[start:note.after]
		// An orphan summary result can become a tool result on a later
		// projection. Count user messages in this view, not the old one.
		for _, item := range segment {
			if compaction.IsUserMessage(item) {
				users++
			}
		}
		prefix.notes[i].users = users
		out = append(out, segment...)
		out = append(out, note.item)
		start = note.after
	}

	return append(out, view[start:]...)
}

// A filtered deadline is not a reason to answer an old message again.
// Check the new tail, not the summary or the user-role progress notes.
func (r *progressRequest) hasFreshInput(raw []llm.Item, record *compaction.Record, history *toolHistory) bool {
	start := max(record.Floor+1, r.prior.through)
	if start >= len(raw) {
		return false
	}
	tail := turnTail{}.after(raw[start:])
	if tail.User || !tail.Results {
		return tail.User
	}
	if start <= record.Covered {
		// A compaction since the last answer may summarize a new result.
		return true
	}
	rec := *record
	history.alignDesktopTail(&rec, raw)
	before := compaction.ProjectTail(raw[1+rec.Covered:start], rec)
	after := compaction.ProjectTail(raw[1+rec.Covered:], rec)
	for _, item := range after[min(len(before), len(after)):] {
		if item.Type == llm.ItemToolResult || compaction.IsUserMessage(item) {
			return true
		}
	}

	return false
}

func (update deadlineUpdate) note(at marker, raw []llm.Item, record *compaction.Record, history *toolHistory) llm.Item {
	if record == nil || update.call > record.Covered {
		if record != nil {
			// Project only through this occurrence. A later call can have
			// the same ID, and a clear can suppress earlier duplicates.
			rec := *record
			history.alignDesktopTail(&rec, raw)
			tail := raw[1+rec.Covered : update.call+1]
			at.n = 0
			for _, item := range compaction.ProjectTail(tail, rec) {
				if call, ok := item.Data.(llm.ToolCall); ok && call.CallID == at.id {
					at.n++
				}
			}
		}
		text := fmt.Sprintf("Progress for still-running tool call %q (occurrence %d):\n%s", at.id, at.n, update.output[0].Value)

		return llm.Item{Type: llm.ItemMessage, Data: llm.Message{Role: llm.RoleUser, Text: text}}
	}
	r := llm.ToolResult{CallID: at.id, Output: update.output}
	note := llm.Item{Type: llm.ItemToolResult, Data: r}

	return compaction.ProjectTail([]llm.Item{note}, compaction.Record{})[0]
}

// wakePolicy is the coordinator's wake policy: the model is not woken just
// to hear that a call is still running. A turn's results wait until every
// call it issued has finished, or a call has run for hold (wakeHold when
// 0). A wait_shell or wait_agent call is held for its own timeout, and an
// advisor call for the advisor's (waitHold).
func wakePolicy(hold, maxWait, advisor time.Duration, agents engine.Subagents) coordinator.WakePolicy {
	hold = cmp.Or(hold, wakeHold)

	return coordinator.WakePolicy{Hold: hold, CallHold: waitHold(hold, maxWait, advisor, agents), Progress: progress}
}

// waitHold holds a call that may last longer than hold until its timeout
// passes, plus waitSlack, so the model is not woken only to wait again: a
// wait, or an advisor call; any other call keeps hold (0).
func waitHold(hold, maxWait, advisor time.Duration, agents engine.Subagents) func(llm.ToolCall) time.Duration {
	return func(call llm.ToolCall) time.Duration {
		// A desktop action owns its execution timeout, but consent can
		// take arbitrarily long. Only completion or cancellation should
		// wake the model; the coordinator has no infinite-hold sentinel.
		if call.Name == mcp.ComputerTool {
			return math.MaxInt64
		}
		timeout, ok := shellWaitTimeout(call, maxWait)
		if !ok {
			timeout, ok = advisorHold(call, advisor)
		}
		if !ok && agents != nil {
			timeout, ok = agents.WaitTimeout(call.Name, json.RawMessage(call.Arguments))
		}
		if !ok || timeout+waitSlack <= hold {
			return 0
		}

		return timeout + waitSlack
	}
}

// progress is a running call's output so far (bash.Progress), then how to
// stop it: its process group, which a kill of the session's own commands
// may signal from any sandbox (commands.ownKill). In the sandbox a
// command cannot see another command's processes on Linux, nor signal
// them on macOS, so the group is the one handle the model has.
func progress(ops []operation.Operation) string {
	out := bash.Progress(ops)
	for _, op := range ops {
		state, err := operation.DecodeShellState(op)
		if op.Type != operation.TypeShell || err != nil || state.ProcessGroupID <= 1 {
			continue
		}
		hint := fmt.Sprintf("uah: it runs as process group %d; to stop it, run kill -- -%d", state.ProcessGroupID, state.ProcessGroupID)
		out = strings.TrimSpace(out + "\n" + hint)
	}

	return out
}
