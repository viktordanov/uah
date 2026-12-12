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
	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/sandbox"
)

// modeCell is a run's permission mode. The Bash tool reads it for each
// command, the switcher for each model request, and the ask for each
// approval, so Run.SetMode applies from the next of each.
type modeCell struct {
	mu   sync.Mutex
	mode approval.Mode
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
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.mode
}

func (c *modeCell) set(m approval.Mode) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.mode = m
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
		mode := w.mode.get()
		if w.bash != nil {
			model.Tools = bashTools(model.Tools, *w.bash, w.policy(req, mode.Sandbox()))
		}
		if w.prepared == nil || !w.prepared.modeChanged(mode) {
			return model
		}
		f := w.facts(req, mode.Sandbox()) //nolint:contextcheck,nolintlint // Linux probes bwrap with its own timeout.
		text := w.permissionUpdate(ctx, req, mode, f)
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

func (s *preparedState) modeChanged(mode approval.Mode) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	return mode != s.mode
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
