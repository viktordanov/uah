package embedded

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/google/uuid"
	"github.com/viktordanov/uah-core/harness/inbox"
	"github.com/viktordanov/uah-core/harness/llm"

	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/contextprep"
	"github.com/viktordanov/uah/internal/session"
)

// agent is one in-process coordinator run. It implements harness.Process;
// Send and the setters reach it while it runs.
type agent struct {
	ctx    context.Context
	cancel context.CancelFunc
	inputs *inbox.Inbox
	llm    *switcher
	// compactor, mode, and stopApprovals are set once the agent is wired.
	compactor *compactor
	mode      *modeCell
	// stopApprovals also releases the coordinator from a goal probe
	// before it reads a graceful stop from the inbox.
	stopApprovals context.CancelFunc
	// prepare supplies skills and context corrections for a live input,
	// or a fresh baseline for a clear (nil input).
	prepare func(context.Context, *core.UserInput, string) liveBatch

	interrupted atomic.Bool
	stopOnce    sync.Once
	done        chan struct{}
	code        int
}

func (a *agent) Done() <-chan struct{} { return a.done }

func (a *agent) ExitCode() int {
	<-a.done

	return a.code
}

// Interrupt submits a hard stop: the coordinator cancels the model call and
// the tools, records their state, and returns.
func (a *agent) Interrupt() {
	a.stopOnce.Do(func() {
		a.interrupted.Store(true)
		if a.compactor != nil {
			a.compactor.interrupt()
		}
		if a.stopApprovals != nil {
			a.stopApprovals()
		}
		if err := a.control(inbox.ControlMessage{Mode: inbox.StopHard, Reason: "interrupted by the user"}); err != nil {
			a.cancel()
		}
	})
}

// Terminate and Kill cancel the coordinator; its tools stop with it.
func (a *agent) Terminate() { a.interrupted.Store(true); a.cancel() }
func (a *agent) Kill()      { a.Terminate() }

// Send delivers a message to the running agent, after the skills it
// mentions.
func (a *agent) Send(in core.UserInput) error {
	return a.prepareLive(a.ctx, &in, "")()
}

// Clear drops the context before the next model request (/clear).
func (a *agent) Clear(id string) error { return a.prepareLive(a.ctx, nil, id)() }

// Preparing messages never submits them. A clear records the new
// baseline first so it is durable on resume. The session retries a
// clear next run if this one ends before the record is saved.
func (a *agent) prepareLive(ctx context.Context, in *core.UserInput, clearID string) func() error {
	var batch liveBatch
	if a.prepare != nil {
		batch = a.prepare(ctx, in, clearID)
	} else if in != nil {
		batch.messages = []core.UserInput{*in}
	}

	return func() error {
		select {
		case <-a.done:
			return errStopped
		default:
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		var reserved bool
		if in == nil {
			var superseded bool
			reserved, superseded = a.compactor.expectClear(batch.messages)
			if superseded {
				return nil
			}
		}
		if batch.commit != nil {
			batch.messages = batch.commit()
		}
		if err := a.deliver(batch.messages); err != nil {
			return err
		}
		if in == nil && !reserved {
			a.compactor.requestCompaction(compaction.TriggerClear, "", clearID)
		}

		return nil
	}
}

func (a *agent) deliver(messages []core.UserInput) error {
	for _, m := range messages {
		input, err := messageInput(m)
		if err != nil {
			return err
		}
		if err := a.submit(input); err != nil {
			return err
		}
	}

	return nil
}

// messageInput is a message as the inbox takes it: the user's, or a
// developer message (core.RoleDeveloper) such as the prepared context.
func messageInput(in core.UserInput) (inbox.Input, error) {
	// The coordinator drops the inbox ID when it builds model input.
	// Quote a lookalike while its origin is still known, so a notification
	// cannot replace the genuine prepared baseline or a retained update.
	if in.Role == core.RoleDeveloper && !strings.HasPrefix(in.ID, preparedID) &&
		(contextprep.IsPrepared(in.Text) || contextprep.Topic(in.Text) != "") {
		in.Text = "Quoted developer message\n" + in.Text
	}
	payload, err := json.Marshal(in.Text)
	if err != nil {
		return inbox.Input{}, fmt.Errorf("failed to encode message: %w", err)
	}
	kind, origin := inbox.InputExternal, in.Origin
	if in.Role == core.RoleDeveloper {
		kind, origin = inbox.InputDeveloper, "" // uah's, never the user's
	}

	return inbox.Input{ID: inbox.ID(in.ID), Kind: kind, Payload: payload, Origin: origin}, nil
}

// controlInput is a control message as the inbox takes it.
func controlInput(msg inbox.ControlMessage) (inbox.Input, error) {
	payload, err := json.Marshal(msg)
	if err != nil {
		return inbox.Input{}, fmt.Errorf("failed to encode control: %w", err)
	}

	return inbox.Input{ID: inbox.ID(uuid.NewString()), Kind: inbox.InputControl, Payload: payload}, nil
}

func (a *agent) SetEffort(effort string) error {
	a.compactor.cancelBackground()
	if err := a.llm.setEffortMode(effort); err != nil {
		return err
	}

	return a.control(inbox.ControlMessage{Mode: inbox.UpdateSettings, Parameters: inbox.Settings{ReasoningEffort: reasoningEffort(effort)}})
}

func (a *agent) SetModel(model string) error {
	a.compactor.cancelBackground()
	a.llm.setModel(model)

	return nil
}

func (a *agent) SetServiceTier(tier string) error {
	a.compactor.cancelBackground()

	return a.llm.setTier(tier)
}

func (a *agent) SetAdaptiveEffort(value string) error {
	a.compactor.cancelBackground()
	a.llm.setAdaptive(session.AdaptiveSteps(value))

	return nil
}

// Compact compacts the context before the next model request, the summary
// focused on focus when it is not empty.
func (a *agent) Compact(focus string) error {
	select {
	case <-a.done:
		return errStopped
	default:
	}
	a.compactor.requestCompaction(compaction.TriggerManual, focus, "")

	return nil
}

func (a *agent) control(msg inbox.ControlMessage) error {
	input, err := controlInput(msg)
	if err != nil {
		return err
	}

	return a.submit(input)
}

func (a *agent) submit(in inbox.Input) error {
	select {
	case <-a.done:
		return errStopped
	default:
	}
	if err := a.inputs.Submit(a.ctx, in); err != nil {
		return fmt.Errorf("failed to reach the agent: %w", err)
	}

	return nil
}

// effortUltra is the effort above max, which the runner does not know; the
// runner runs at max and the switcher sends ultra.
const effortUltra = "ultra"

// effortPersistent is Codex's persistent mode, which has no rank among the
// levels: the runner holds high in its place and the switcher sends
// "disabled" (variant).
const effortPersistent = "persistent"

// reasoningEffort maps a thinking level as the runner does: unknown levels,
// persistent among them, are high, and ultra is max for the runner.
func reasoningEffort(level string) llm.ReasoningEffort {
	switch level {
	case "low":
		return llm.ReasoningEffortLow
	case "medium":
		return llm.ReasoningEffortMedium
	case "xhigh":
		return llm.ReasoningEffortXHigh
	case "max", effortUltra:
		return llm.ReasoningEffortMax
	default:
		return llm.ReasoningEffortHigh
	}
}
