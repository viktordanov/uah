package embedded

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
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
	pending  map[marker][]llm.ToolResultOutput
	built    map[marker]position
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
	b := &progressBuilder{Builder: builder, history: history, pending: make(map[marker][]llm.ToolResultOutput)}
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
	for at := range b.built {
		delete(b.pending, at)
	}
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
	b.built = make(map[marker]position)
	b.history.mu.Lock()
	defer b.history.mu.Unlock()
	for _, start := range b.history.calls {
		at := start.at
		p := pos[at]
		if b.pending[at] == nil || p.result == 0 {
			continue
		}
		r, ok := result.Request.Input[p.result].Data.(llm.ToolResult)
		if ok && len(r.Output) == 1 && r.Output[0].Kind == llm.ToolResultText && r.Output[0].Value == contextbuilder.ToolCallRunningPayload {
			r.Output = b.pending[at]
			result.Request.Input[p.result].Data = r
			b.built[at] = p
		}
	}
	for at := range b.pending {
		if _, ok := b.built[at]; !ok {
			delete(b.pending, at)
		}
	}

	return result, err
}

type deadlinePositions struct{}

// Bind only positions verified by this build, not text that a command
// could have printed. Each build owns a new map, immutable after binding.
func (b *progressBuilder) bind(next requestBinder) requestBinder {
	return func(ctx context.Context, id session.TurnID) context.Context {
		ctx = next(ctx, id)
		if len(b.built) != 0 {
			ctx = context.WithValue(ctx, deadlinePositions{}, b.built)
		}
		return ctx
	}
}

// A summary can cover the running placeholder before its deadline fires.
// Deliver the update like any late result of a summarized call, only in
// this request. A clear covers the call itself: never restore its output.
func summarizedProgress(ctx context.Context, input, view []llm.Item, floor, covered int) []llm.Item {
	built, _ := ctx.Value(deadlinePositions{}).(map[marker]position)
	var indices []int
	for _, p := range built {
		if p.call > floor && p.result <= covered {
			indices = append(indices, p.result)
		}
	}
	slices.Sort(indices)
	for _, i := range indices {
		view = append(view, compaction.ProjectTail(input[i:i+1], compaction.Record{})...)
	}

	return view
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
