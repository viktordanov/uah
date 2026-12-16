package embedded

import (
	"context"
	"slices"
	"strings"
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
			defs[i].Tool = bashFor(d.Tool, describePolicy(r.policy()))
		}
	}

	return defs
}

// Use one set of accepted additional roots for Bash and the developer
// message. Keep the unmodified policy for availability and enforcement.
type permissionView struct {
	sandbox.Policy

	additional []string
}

func describePolicy(p sandbox.Policy) permissionView {
	return permissionView{Policy: p, additional: p.AdditionalWritableRoots()}
}

// permissions snapshots the applied mode and its policy together. The
// grant version belongs to the exact root list used to build this policy.
func (w *wiring) permissions(req core.Request) (permissionState, permissionView) {
	var state permissionState
	state.mode, state.revision = w.mode.snapshot()
	var policy sandbox.Policy
	if w.e.cfg.Sandbox != nil {
		policy, state.grants = w.policyVersion(req, state.mode.Sandbox())
	}

	view := describePolicy(policy)
	if len(view.additional) != 0 {
		state.roots = fingerprint(strings.Join(view.additional, "\x00"))
	}

	return state, view
}

// permissionRequest takes one mode snapshot for the Bash definition and
// the prepared context on a live request. A settings change does not
// cancel the response in flight, inject a user turn or wake the model.
// Until the next submit records the change, put it after both the last
// user input and any newer baseline or permission update. This position
// stays stable through a sequence of tool results.
func (w *wiring) permissionRequest(req core.Request) func(context.Context, llm.Request) llm.Request {
	render := func(ctx context.Context, model llm.Request, state permissionState, policy permissionView) llm.Request {
		if w.bash != nil {
			model.Tools = bashTools(model.Tools, *w.bash, policy)
		}
		if w.prepared == nil || !w.prepared.modes.changed(state, model.Input) {
			return model
		}
		text := w.prepared.modes.correction(ctx, state, func() string {
			f := w.facts(req, policy) //nolint:contextcheck,nolintlint // Linux probes bwrap with its own timeout.
			return w.permissionUpdate(ctx, req, state.mode, f)
		})
		note := llm.Item{Type: llm.ItemMessage, Data: llm.Message{Role: llm.RoleDeveloper, Text: text}}
		at := permissionPosition(ctx, model.Input)
		model.Input = slices.Insert(slices.Clip(model.Input), at, note)

		return model
	}

	return func(ctx context.Context, model llm.Request) llm.Request {
		if w.bash == nil && w.prepared == nil {
			return model
		}
		for {
			state, policy := w.permissions(req)
			candidate := render(ctx, model, state, policy)
			// Even a configured link can move during a slow probe.
			// Rebuild both Bash and guidance from the unmodified request.
			if ctx.Err() != nil || w.permissionsCurrent(req, state) {
				return candidate
			}
		}
	}
}

// Deadline notes are user-role messages only on the wire. Match by user
// ordinal, since skill projection can remove intervening developer items.
func permissionPosition(ctx context.Context, input []llm.Item) int {
	var notes []progressNote
	if r := currentProgress(ctx); r != nil && r.projected != nil {
		notes = r.projected.notes
	}
	at, users := len(input), 0
	for i, item := range input {
		if compaction.IsUserMessage(item) {
			if len(notes) > 0 && notes[0].users == users {
				notes = notes[1:]
				continue
			}
			users++
			if !compaction.IsHeartbeat(item) {
				at = i + 1
			}
		} else if permissionGuidance(item) != "" {
			at = i + 1
		}
	}

	return at
}

func (w *wiring) permissionsCurrent(req core.Request, state permissionState) bool {
	if p := w.e.cfg.Sandbox; p != nil && state.mode.Sandbox() == sandbox.WorkspaceWrite {
		// Resolving a configured root or checking a grant against it
		// can change the accepted set without a grant or mode change.
		if len(p.WritableRoots) != 0 || state.grants != 0 {
			if current, _ := w.permissions(req); current != state {
				return false
			}
		}
		// Root resolution itself can block. Check both versions last.
		if w.grants.Version() != state.grants {
			return false
		}
	}
	_, revision := w.mode.snapshot()

	return revision == state.revision
}

func permissionGuidance(item llm.Item) string {
	msg, ok := item.Data.(llm.Message)
	if ok && msg.Role == llm.RoleDeveloper && (contextprep.IsPrepared(msg.Text) || contextprep.Topic(msg.Text) == contextprep.SandboxTopic) {
		return msg.Text
	}

	return ""
}

// A tool result can build a request while a steer is still preparing
// its permission note. Use the last guidance in that particular request.
// Replayed guidance already matched the startup policy or was corrected at
// open. Never wait here on the checkout and instruction probes.
type preparedModes struct {
	mu      sync.Mutex
	ready   bool
	initial permissionState
	notes   map[string]permissionState // only changes to the run's initial policy
	live    *liveCorrection
}

type permissionState struct {
	mode             approval.Mode
	revision, grants uint64
	roots            string // a configured link can change without a new grant
}

// Returning to the policy already in the request needs no extra note.
// The revision matters only when reusing an earlier live render.
func (s permissionState) matches(other permissionState) bool {
	return s.mode == other.mode && s.grants == other.grants && s.roots == other.roots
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

func (m *preparedModes) remember(state permissionState, corrections []core.UserInput) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.ready {
		m.initial, m.ready = state, true
	}
	for _, in := range corrections {
		if !contextprep.IsPrepared(in.Text) && contextprep.Topic(in.Text) != contextprep.SandboxTopic {
			continue
		}
		m.live = nil
		if state.matches(m.initial) {
			if len(m.notes) > 0 {
				delete(m.notes, fingerprint(in.Text))
			}
			continue
		}
		if m.notes == nil {
			m.notes = make(map[string]permissionState)
		}
		m.notes[fingerprint(in.Text)] = state
	}
}

func (m *preparedModes) changed(state permissionState, input []llm.Item) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.notes) == 0 {
		return !state.matches(m.initial) // most runs need no scan
	}
	for _, item := range slices.Backward(input) {
		text := permissionGuidance(item)
		if text == "" {
			continue
		}
		if delivered, ok := m.notes[fingerprint(text)]; ok {
			return !state.matches(delivered)
		}

		break
	}

	return !state.matches(m.initial)
}

// bashTools keeps the offered definition in step with the active policy.
func bashTools(tools []llm.Tool, base llm.Tool, policy permissionView) []llm.Tool {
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
func bashFor(base llm.Tool, p permissionView) llm.Tool {
	if p.Mode == sandbox.FullAccess {
		return base
	}

	return bashWithEscalation(base, p)
}
