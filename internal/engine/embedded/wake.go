package embedded

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"strings"
	"time"

	"github.com/viktordanov/uah-core/harness/contextbuilder"
	"github.com/viktordanov/uah-core/harness/coordinator"
	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah-core/harness/operation"
	"github.com/viktordanov/uah-core/harness/tool/bash"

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

	deadline bool
	pending  map[string][]llm.ToolResultOutput
	built    map[string][]llm.ToolResultOutput
}

func withReplayableProgress(builder contextbuilder.Builder, wake *coordinator.WakePolicy, desktopBridge bool) contextbuilder.Builder {
	if !desktopBridge {
		return builder
	}
	b := &progressBuilder{Builder: builder, pending: make(map[string][]llm.ToolResultOutput)}
	// The coordinator calls Progress immediately before AddToolResult
	// on its own goroutine. Never guess from command output.
	progressFn := wake.Progress
	wake.Progress = func(ops []operation.Operation) string {
		b.deadline = true
		return progressFn(ops)
	}

	return b
}

func (b *progressBuilder) AddToolResult(id string, payload []llm.ToolResultOutput, running bool) {
	if b.deadline {
		b.deadline = false
		b.pending[id] = payload
		return
	}
	delete(b.pending, id)
	b.Builder.AddToolResult(id, payload, running)
}

// A committed request can still be rebuilt for an effort change or
// canceled by a steer during consent. Only a response consumes progress.
// Deadlines that fired during inference belong to the next request.
func (b *progressBuilder) AddModelResponse(response llm.Response) {
	for id := range b.built {
		delete(b.pending, id)
	}
	b.built = nil
	b.Builder.AddModelResponse(response)
}

func (b *progressBuilder) Build() (contextbuilder.Result, error) {
	result, err := b.Builder.Build()
	b.built = maps.Clone(b.pending)
	remaining := maps.Clone(b.pending)
	for i := len(result.Request.Input) - 1; i >= 0 && len(remaining) != 0; i-- {
		r, ok := result.Request.Input[i].Data.(llm.ToolResult)
		if ok && remaining[r.CallID] != nil && len(r.Output) == 1 &&
			r.Output[0].Kind == llm.ToolResultText && r.Output[0].Value == contextbuilder.ToolCallRunningPayload {
			r.Output = remaining[r.CallID]
			result.Request.Input[i].Data = r
		}
		if ok {
			delete(remaining, r.CallID)
		}
	}

	return result, err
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
