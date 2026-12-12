package embedded

import (
	"context"
	"slices"
	"sync"

	"github.com/viktordanov/uagent/core"

	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah-core/harness/tool"

	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/contextprep"
	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/sandbox"
)

// modeCell is a run's permission mode. The Bash tool reads it for each
// command, the switcher for each model request, and the ask for each
// approval, so Run.SetMode applies from the next of each.
type modeCell struct {
	mu       sync.Mutex
	mode     approval.Mode
	revision uint64
}

// newModeCell starts with the run's mode, else the configured sandbox's.
func newModeCell(opts engine.Options, cfg Config) *modeCell {
	m := opts.Mode
	if m == "" && cfg.Sandbox != nil {
		m = approval.ModeFor(cfg.Sandbox.Mode)
	}

	return &modeCell{mode: m}
}

func (c *modeCell) get() approval.Mode {
	mode, _ := c.snapshot()

	return mode
}

// The revision also detects a switch away and back between requests.
func (c *modeCell) snapshot() (approval.Mode, uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.mode, c.revision
}

func (c *modeCell) set(m approval.Mode) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.mode != m {
		c.mode = m
		c.revision++
	}
}

// SetMode changes the permission mode from the next command, model
// request, and approval.
func (a *agent) SetMode(m approval.Mode) error {
	select {
	case <-a.done:
		return errStopped
	default:
	}
	if _, err := approval.ParseMode(string(m)); err != nil {
		return err // ParseMode names the value
	}
	a.mode.set(m)

	return nil
}

// sandboxRegistry offers the model Bash with the escalation arguments and a
// description of the sandbox of the run's mode at the start. The switcher
// keeps that definition in step with later mode changes (bashTools).
type sandboxRegistry struct {
	tool.Registry

	policy func() sandbox.Policy
}

func (r sandboxRegistry) StaticDefinitions() []tool.Definition {
	defs := r.Registry.StaticDefinitions()
	for i, d := range defs {
		if d.Tool.Name == tool.BashName {
			defs[i].Tool = bashFor(d.Tool, r.policy())
		}
	}

	return defs
}

// permissionRequest takes one mode snapshot for the Bash definition and
// the prepared context on a live request. A settings change does not
// cancel the response in flight, inject a user turn or wake the model.
// Until the next submit records the change, put it after the last user
// input, in the same position throughout a sequence of tool results.
func (w *wiring) permissionRequest(req core.Request) func(context.Context, llm.Request) llm.Request {
	return func(ctx context.Context, model llm.Request) llm.Request {
		mode, revision := w.mode.snapshot()
		if w.bash != nil {
			model.Tools = bashTools(model.Tools, *w.bash, w.policy(req, mode.Sandbox()))
		}
		if w.prepared == nil || !w.prepared.modes.changed(mode, model.Input) {
			return model
		}
		state := permissionState{mode: mode, revision: revision}
		if mode.Sandbox() == sandbox.WorkspaceWrite {
			state.grants = w.grants.Version()
		}
		text := w.prepared.modes.correction(ctx, state, func() string {
			f := w.facts(req, mode.Sandbox()) //nolint:contextcheck,nolintlint // Linux probes bwrap with its own timeout.
			return w.permissionUpdate(ctx, req, mode, f)
		})
		note := llm.Item{Type: llm.ItemMessage, Data: llm.Message{Role: llm.RoleDeveloper, Text: text}}
		at := len(model.Input)
		for i, item := range slices.Backward(model.Input) {
			if compaction.IsUserMessage(item) && !compaction.IsHeartbeat(item) {
				at = i + 1
				break
			}
		}
		model.Input = slices.Insert(slices.Clip(model.Input), at, note)

		return model
	}
}

// A tool result can build a request while a steer is still preparing
// its permission note. Use the last guidance in that particular request.
// Replayed guidance already matched the startup mode or was corrected at
// open. Never wait here on the checkout and instruction probes.
type preparedModes struct {
	initial approval.Mode
	mu      sync.Mutex
	notes   map[string]approval.Mode // only guidance that changed mode during the run
	live    *liveCorrection
}

type permissionState struct {
	mode             approval.Mode
	revision, grants uint64
}

type liveCorrection struct {
	state permissionState
	text  string
}

// Reuse the same correction across tool results until new guidance is
// recorded. Keep module checks outside the lock. A clear or a newer
// render can retire the pending entry before those checks finish.
func (m *preparedModes) correction(ctx context.Context, state permissionState, render func() string) string {
	m.mu.Lock()
	if live := m.live; live != nil && live.state == state && live.text != "" {
		m.mu.Unlock()
		return live.text
	}
	pending := &liveCorrection{state: state}
	m.live = pending
	m.mu.Unlock()

	text := render()
	m.mu.Lock()
	if m.live == pending && ctx.Err() == nil {
		pending.text = text
	}
	m.mu.Unlock()

	return text
}

func (m *preparedModes) remember(mode approval.Mode, corrections []core.UserInput) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, in := range corrections {
		if !contextprep.IsPrepared(in.Text) && contextprep.Topic(in.Text) != contextprep.SandboxTopic {
			continue
		}
		m.live = nil
		if mode == m.initial {
			if len(m.notes) > 0 {
				delete(m.notes, fingerprint(in.Text))
			}
			continue
		}
		if m.notes == nil {
			m.notes = make(map[string]approval.Mode)
		}
		m.notes[fingerprint(in.Text)] = mode
	}
}

func (m *preparedModes) changed(mode approval.Mode, input []llm.Item) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.notes) == 0 {
		return mode != m.initial // most runs need no scan
	}
	for _, item := range slices.Backward(input) {
		msg, ok := item.Data.(llm.Message)
		if !ok || msg.Role != llm.RoleDeveloper || !contextprep.IsPrepared(msg.Text) && contextprep.Topic(msg.Text) != contextprep.SandboxTopic {
			continue
		}
		if delivered, ok := m.notes[fingerprint(msg.Text)]; ok {
			return mode != delivered
		}

		break
	}

	return mode != m.initial
}

// bashTools keeps the offered definition in step with the active policy.
func bashTools(tools []llm.Tool, base llm.Tool, policy sandbox.Policy) []llm.Tool {
	for i, t := range tools {
		if t.Name == tool.BashName {
			out := slices.Clone(tools)
			out[i] = bashFor(base, policy)

			return out
		}
	}

	return tools
}

// bashFor is Bash as the policy describes it: with the escalation
// arguments and a note on the sandbox, or as the runner defines it in full
// access.
func bashFor(base llm.Tool, p sandbox.Policy) llm.Tool {
	if p.Mode == sandbox.FullAccess {
		return base
	}

	return bashWithEscalation(base, p)
}
