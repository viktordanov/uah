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

// Deadline notices have no journal entry. Let the model see progress
// instead of the pending placeholder, but never append a second result
// after a steer has already committed it. Otherwise a later /clear
// fingerprints a different history than the one replay can reconstruct.
type progressBuilder struct {
	contextbuilder.Builder

	history  *toolHistory
	deadline bool
	job      operation.ID
	staged   map[string]bool
	slots    map[marker]position
	pending  map[marker][]llm.ToolResultOutput
	built    map[marker]deadlineUpdate
	request  *progressRequest
}

type deadlineUpdate struct {
	position

	output []llm.ToolResultOutput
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
		staged: make(map[string]bool), slots: make(map[marker]position),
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
	// The builder replaces only staged placeholders. A later completion
	// with this ID can never change a slot committed on an earlier turn.
	if running {
		b.staged[id] = true
	} else {
		delete(b.staged, id)
	}
	b.Builder.AddToolResult(id, payload, running)
}

// A committed request can still be rebuilt for an effort change or
// canceled by a steer during consent. Only a response consumes progress.
// Deadlines that fired during inference belong to the next request.
func (b *progressBuilder) AddModelResponse(response llm.Response) {
	if b.request == nil || !b.request.skipped.Load() {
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
	if err != nil || len(b.staged)+len(b.slots)+len(b.pending) == 0 {
		return result, err
	}
	b.trackSlots(result.Request.Input)
	if len(b.pending) == 0 {
		return result, nil
	}
	b.built = make(map[marker]deadlineUpdate)
	for at, payload := range b.pending {
		p, ok := b.slots[at]
		if !ok {
			delete(b.pending, at)
			continue
		}
		b.built[at] = deadlineUpdate{p, payload}
		if p.result == 0 {
			continue
		}
		r, ok := result.Request.Input[p.result].Data.(llm.ToolResult)
		if ok && r.CallID == at.id {
			r.Output = payload
			result.Request.Input[p.result].Data = r
		}
	}

	return result, err
}

// Build runs immediately before the coordinator commits this suffix.
// Capture the positions of newly staged running results once. A late
// terminal result can contain the exact same text as the placeholder.
func (b *progressBuilder) trackSlots(input []llm.Item) {
	var pos map[marker]position
	if len(b.staged)+len(b.pending) != 0 {
		pos = positions(input)
	}
	b.history.mu.Lock()
	defer b.history.mu.Unlock()
	slots := make(map[marker]position, len(b.history.calls))
	for _, start := range b.history.calls {
		at := start.at
		if p, ok := b.slots[at]; ok {
			slots[at] = p
		} else if b.staged[at.id] && at.n == b.history.counts[at.id] && pos[at].result != 0 {
			slots[at] = pos[at]
		} else if b.pending[at] != nil && pos[at].call > 0 {
			// A terminal result with the same ID can displace an uncommitted
			// placeholder. Retain the call's position for a transient note.
			slots[at] = position{call: pos[at].call}
		}
	}
	b.slots = slots
	clear(b.staged)
}

type progressRequestKey struct{}

type progressRequest struct {
	deadlines map[marker]deadlineUpdate
	changed   chan struct{}
	skipped   atomic.Bool
}

func currentProgress(ctx context.Context) *progressRequest {
	request, _ := ctx.Value(progressRequestKey{}).(*progressRequest)

	return request
}

// Bind only positions verified by this build, not text that a command
// could have printed. Each build owns a new map, immutable after binding.
func (b *progressBuilder) bind(next requestBinder) requestBinder {
	return func(ctx context.Context, id session.TurnID) context.Context {
		ctx = next(ctx, id)
		b.request = &progressRequest{deadlines: b.built, changed: make(chan struct{})}

		return context.WithValue(ctx, progressRequestKey{}, b.request)
	}
}

// A summary or a same-ID completion can remove the running placeholder.
// Deliver the update like a late result, only in this request, and only
// if the call itself survived the last clear.
func detachedProgress(ctx context.Context, view []llm.Item, floor int, covered []llm.Item) []llm.Item {
	request := currentProgress(ctx)
	if request == nil {
		return view
	}
	built := request.deadlines
	var updates []marker
	for at, p := range built {
		if p.call > floor && p.result <= len(covered) {
			updates = append(updates, at)
		}
	}
	slices.SortFunc(updates, func(a, b marker) int { return cmp.Compare(built[a].call, built[b].call) })
	for _, at := range updates {
		update := built[at]
		if update.call > len(covered) {
			// A displaced slot belongs to a still-visible call, not to
			// the earlier result that took the slot in the builder.
			text := fmt.Sprintf("Progress for still-running tool call %q (occurrence %d):\n%s", at.id, visibleOccurrence(at, covered), update.output[0].Value)
			view = append(view, llm.Item{Type: llm.ItemMessage, Data: llm.Message{Role: llm.RoleUser, Text: text}})
			continue
		}
		r := llm.ToolResult{CallID: at.id, Output: update.output}
		note := llm.Item{Type: llm.ItemToolResult, Data: r}
		view = append(view, compaction.ProjectTail([]llm.Item{note}, compaction.Record{})...)
	}

	return view
}

func visibleOccurrence(at marker, covered []llm.Item) int {
	for _, item := range covered {
		if call, ok := item.Data.(llm.ToolCall); ok && call.CallID == at.id {
			at.n--
		}
	}

	return at.n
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
