package embedded

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"runtime"
	"strings"

	"github.com/viktordanov/uagent/core"
	"github.com/viktordanov/uah-core/harness/operation"

	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/contextprep"
	"github.com/viktordanov/uah/internal/instructions"
	"github.com/viktordanov/uah/internal/sandbox"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/internal/shellenv"
)

// prepare leaves the system prompt and recorded prefix byte-for-byte
// unchanged. A new session or /clear gets a baseline. At a submit,
// including a resumed or forked session's, only changed facts follow.
func (w *wiring) prepare(ctx context.Context, req core.Request, messages []core.UserInput, reset bool) []core.UserInput {
	s := w.prepared
	s.mu.Lock()
	defer s.mu.Unlock()
	checkout := contextprep.CurrentCheckout(ctx, req.Workspace)
	workspace := fingerprint(fmt.Sprintf("%q", checkout))
	mode := w.mode.get()
	s.mode = mode
	f := w.facts(req, mode.Sandbox()) //nolint:contextcheck,nolintlint // Linux probes bwrap with its own timeout.
	f.Checkout = &checkout
	permissions := w.permissionFingerprint(req, mode, f)
	project, files, inPrompt := s.project(req, f)
	var corrections []core.UserInput
	if !s.opened || reset {
		text := contextprep.Prepare(ctx, f, w.modules(req).Adapters()...)
		if text != "" {
			corrections = append(corrections, contextMessage(text, workspace, permissions, files))
		}
		s.opened = true
		s.paths = nil
		s.recent = contextprep.Recent{}
		s.known = map[string]string{
			contextprep.WorkspaceTopic: workspace, contextprep.SandboxTopic: permissions, contextprep.InstructionsTopic: files,
		}
		// The system prompt stays fixed within an engine. If a project
		// file has changed since setup, a clear still needs its correction.
		if !inPrompt {
			delete(s.known, contextprep.InstructionsTopic)
		}
	}
	corrections = s.change(corrections, contextprep.WorkspaceTopic, workspace, contextprep.Update(contextprep.WorkspaceTopic, checkout.Correction()))
	if permissions != s.known[contextprep.SandboxTopic] {
		corrections = s.change(corrections, contextprep.SandboxTopic, permissions, w.permissionUpdate(ctx, req, mode, f))
	}
	if s.source != nil {
		corrections = s.change(corrections, contextprep.InstructionsTopic, files, contextprep.Update(contextprep.InstructionsTopic, project))
		corrections = s.pathRules(corrections, messages)
	}

	return append(corrections, messages...)
}

// clearInput rebuilds the baseline when a clear does not reopen the store.
func (w *wiring) clearInput(ctx context.Context, req core.Request) func() []core.UserInput {
	if w.prepared == nil {
		return nil
	}

	return func() []core.UserInput { return w.prepare(ctx, req, nil, true) }
}

// liveInput handles a user steering the current run. Developer notices
// never trigger Git probes, discovery or fresh context messages.
func (w *wiring) liveInput(ctx context.Context, req core.Request) func(core.UserInput) []core.UserInput {
	return func(in core.UserInput) []core.UserInput {
		messages := w.withMentions(req, []core.UserInput{in})
		if w.prepared != nil && in.Role != core.RoleDeveloper {
			messages = w.prepare(ctx, req, messages, false)
		}

		return messages
	}
}

// The fork's session-local $TMPDIR gets its own note. Persistent budgets
// and deadlines have their own messages too. Neither invalidates the
// sandbox fingerprint.
func (w *wiring) permissionFingerprint(req core.Request, mode approval.Mode, f contextprep.Facts) string {
	var roots, readOnly []string
	if w.e.cfg.Sandbox != nil {
		policy := w.policy(req, mode.Sandbox())
		readOnly = policy.ReadOnly
		if mode.Sandbox() == sandbox.WorkspaceWrite {
			roots = policy.WritableRoots
		}
	}

	return fingerprint(fmt.Sprintf("%q/%q/%t/%q/%q", mode, f.Sandbox.Mode, f.Sandbox.Network, roots, readOnly))
}

func (w *wiring) permissionUpdate(ctx context.Context, req core.Request, mode approval.Mode, f contextprep.Facts) string {
	text := fmt.Sprintf("Current permission mode: %s. This replaces the earlier sandbox guidance.", cmp.Or(mode, approval.ModeWorkspace))
	if f.Sandbox.Mode != "" {
		notes := contextprep.SandboxNotes{Modules: w.modules(req)}
		text += "\n" + notes.Correction(ctx, f)
		text += fmt.Sprintf("\nSandbox network access: %t.", f.Sandbox.Network)
		if p := w.policy(req, mode.Sandbox()); p.Mode == sandbox.WorkspaceWrite && len(p.WritableRoots) > 0 {
			text += fmt.Sprintf("\nAdditional writable roots: %q.", p.WritableRoots)
		}
	} else if w.e.cfg.Sandbox != nil && mode.Sandbox() != sandbox.FullAccess {
		text += "\nNo sandbox is available here. Commands require approval."
	} else {
		text += "\nCommands have no active sandbox."
	}

	return contextprep.Update(contextprep.SandboxTopic, text)
}

// forkNote is what a fork's first run is told of its own $TMPDIR, when
// the history it copied names its parent's (Engine.Fork, forkTempPath);
// "" otherwise. Once the run's store records it, the wiring removes the
// file (doneForkNote), so a later run does not repeat it.
func (w *wiring) forkNote(req core.Request, messages []core.UserInput) string {
	parent, err := os.ReadFile(forkTempPath(w.l.SessionsDir, req.SessionID))
	if err != nil || w.e.cfg.Sandbox == nil {
		return ""
	}

	dir := session.TempDir(w.l.SessionsDir, req.SessionID)
	for _, m := range messages {
		if strings.HasPrefix(m.ID, preparedID) && m.Role == core.RoleDeveloper && contextprep.Topic(m.Text) == contextprep.SandboxTopic && strings.Contains(m.Text, dir) {
			return fmt.Sprintf(compaction.ForkNotePrefix+". The new sandbox note gives your scratch directory. %s belongs to your parent.", parent)
		}
	}

	return fmt.Sprintf(forkTempNote, dir, parent)
}

// doneForkNote removes a fork's note once the store has recorded the run's
// messages with it.
func (w *wiring) doneForkNote(req core.Request, s runStore) {
	if w.prepared != nil && len(s.early) > 0 {
		_ = os.Remove(forkTempPath(w.l.SessionsDir, req.SessionID))
	}
}

// forkTempNote corrects the prepared context a fork copied from its parent.
const forkTempNote = compaction.ForkNotePrefix + ", with a session of your own: $TMPDIR (%s) is your private scratch directory, writable in every mode, and %s, which the context above names, is your parent's, not yours."

// facts are what the adapters know about the session: its workspace and
// the instruction files in its system prompt, or the ones its system
// prompt leaves out, the shell its commands run in, and the sandbox of its
// permission mode when it starts, with the session's private $TMPDIR.
func (w *wiring) facts(req core.Request, mode sandbox.Mode) contextprep.Facts {
	f := contextprep.Facts{
		Workspace: req.Workspace, GOOS: runtime.GOOS,
		MaxOutputLength: operation.DefaultMaxOutputLength,
		Subagent:        strings.HasPrefix(req.SessionID, session.SubagentIDPrefix),
		InstructionsOff: w.e.cfg.InstructionsOff,
		ToolBridge:      w.offersBridge(w.e.scope(req.SessionID), policyDisallow(w.e.cfg.Tools, w.e.scope(req.SessionID).disallow(req.DisallowedTools))),
	}.WithEnvironment(w.getenv, w.commandEnv())
	if !f.InstructionsOff {
		if w.e.cfg.hostPrompt(req.SystemPrompt) && instructions.HasProject(req.SystemPrompt) {
			f.InstructionFiles = w.e.cfg.InstructionFiles
		} else {
			f.OmittedInstructionFiles = w.e.cfg.InstructionFiles // a replacement prompt such as /review's
		}
	}
	if w.e.cfg.Sandbox == nil {
		return f
	}
	p := w.policy(req, mode)
	if mode == sandbox.FullAccess {
		return f
	}
	if _, err := p.Wrap([]string{f.Shell}); err != nil {
		return f // no sandbox on this system: commands ask instead
	}
	f.Sandbox = contextprep.Sandbox{Mode: string(mode), Network: p.Network, TempDir: p.TempDir}

	return f
}

// modules are the session's context modules: the built-ins, the user's
// and the project's, and the library's the configuration turns on. A
// module's check runs in a read-only sandbox with no network, with only
// PATH and HOME; without a sandbox, checks do not run.
func (w *wiring) modules(req core.Request) *contextprep.Modules {
	var check contextprep.Checker
	if w.e.cfg.Sandbox != nil {
		p := sandbox.Policy{Mode: sandbox.ReadOnly, Workspace: req.Workspace}
		check = contextprep.ExecChecker(p.Wrap, []string{"PATH=" + w.getenv("PATH"), "HOME=" + w.getenv("HOME")})
	}

	return contextprep.Load(w.e.cfg.ContextModules.Sources(req.Workspace, check))
}

// commandEnv reads the variables context preparation reports as commands
// see them: through the environment policy where the sandboxing shell
// applies it, else as they are.
func (w *wiring) commandEnv() func(string) string {
	if w.e.cfg.Sandbox == nil {
		return w.getenv
	}

	return w.e.cfg.Env.Getenv(w.getenv, shellenv.Keys...)
}

// shell is the user's shell, which commands run in: $SHELL, else the
// login shell, else /bin/sh (shellenv.Resolve).
func (w *wiring) shell() string { return shellenv.Current(w.getenv).Path }
