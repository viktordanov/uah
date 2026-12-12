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
func (w *wiring) prepare(ctx context.Context, req core.Request, s *preparedState, messages []core.UserInput, clearID string) liveBatch {
	reset := clearID != ""
	s.mu.Lock()
	defer s.mu.Unlock()
	checkout := contextprep.CurrentCheckout(ctx, req.Workspace)
	root := s.workspaceKey(req.Workspace)
	workspace := root + "." + fingerprint(fmt.Sprintf("%q", checkout))
	state, policy := w.permissions(req)
	f := w.facts(req, policy) //nolint:contextcheck,nolintlint // Linux probes bwrap with its own timeout.
	if s.draft != nil && ctx.Err() != nil {
		return liveBatch{}
	}
	f.Checkout = &checkout
	permissions := permissionFingerprint(state.mode, policy, f)
	var corrections []core.UserInput
	if s.draft == nil && s.changedWorkspace(root) {
		// Relative mentions from the old workspace must not cross a
		// later live clear just because their tasks are unanswered.
		s.pending.tasks, s.recovered = nil, nil
		// A new baseline supersedes the old topics but must never
		// restore the last readable project from a different directory.
		if reset {
			s.lastProject = ruleUpdate{}
		} else {
			corrections = s.withdrawRules(corrections)
		}
	}
	project := s.project(req, f)
	var clearBase *preparedState
	var deferred *deferredScopes
	if !s.opened || reset {
		// Only record what the baseline actually delivers. When the
		// project has changed since setup, its own correction (and its
		// fingerprint) may not be durable yet after an interruption.
		var version string
		if project.inPrompt {
			version = project.version
			s.lastProject = ruleUpdate{} // the prompt supplies the new baseline
		}
		text := contextprep.Prepare(ctx, f, w.modules(req).Adapters()...)
		corrections = append(corrections, contextMessage(cmp.Or(text, contextprep.Empty), workspace, permissions, version))
		s.opened = true
		// A pending steer survives the clear. Recheck its named paths
		// from scratch, discarding changes for unrelated earlier tasks.
		var pending string
		scopes := &s.pending
		if reset && s.draft != nil {
			// A clear builds a complete replacement on the worker, not
			// just a delta. Only the live task queue keeps changing.
			clearBase, s.draft = s.draft.base, nil
			scopes = &clearBase.pending
		}
		s.paths, pending, deferred = scopes.paths(s.directoryRules)
		if pending != "" {
			// Keep only the first surviving input's digest in the opaque ID.
			corrections[0].ID = preparedID + liveBaseline + pending + "." + strings.TrimPrefix(corrections[0].ID, preparedID)
		}
		if reset {
			corrections[0].ID = markClear(corrections[0].ID, clearID, clearBase == nil)
		}
		s.archiveBaseline(corrections[0].ID, project)
		s.recent = contextprep.NewRecent(version == omittedRulesVersion)
		s.delivered = nil
		prior := s.directoryRules
		s.directoryRules = nil
		s.known = map[string]string{
			contextprep.WorkspaceTopic: workspace, contextprep.SandboxTopic: permissions, contextprep.InstructionsTopic: version,
		}
		s.carryPendingDirectories(prior)
	}
	corrections = s.change(corrections, contextprep.WorkspaceTopic, workspace, contextprep.Update(contextprep.WorkspaceTopic, checkout.Correction()))
	if permissions != s.known[contextprep.SandboxTopic] {
		corrections = s.change(corrections, contextprep.SandboxTopic, permissions, w.permissionUpdate(ctx, req, state.mode, f))
	}
	var out []core.UserInput
	var retry *deferredSteer
	if s.source != nil {
		corrections = s.projectChange(corrections, project)
		retry = s.afterClear(corrections, messages)
		out = s.withTaskRules(corrections, messages)
	} else {
		out = append(s.withdrawRules(corrections), messages...)
	}
	batch := liveBatch{messages: out}
	if clearBase != nil {
		batch.commit = func() []core.UserInput {
			clearBase.acceptClear(s, state, corrections, deferred)

			return out
		}
	} else if draft := s.draft; draft != nil {
		batch.commit = func() []core.UserInput {
			return draft.base.acceptSteer(state, draft.paths, out, retry)
		}
	} else {
		s.modes.remember(state, corrections)
	}

	return batch
}

// liveInput handles a steer or a clear (nil input). Developer notices
// never trigger Git probes, discovery or fresh context messages.
func (w *wiring) liveInput(req core.Request) func(context.Context, *core.UserInput, string) liveBatch {
	return func(ctx context.Context, in *core.UserInput, clearID string) liveBatch {
		if in == nil {
			if w.prepared == nil {
				return liveBatch{}
			}

			return w.prepare(ctx, req, w.prepared.liveDraft(), nil, ensureClearID(clearID))
		}
		messages := w.withMentions(req, []core.UserInput{*in})
		if w.prepared != nil && in.Role != core.RoleDeveloper {
			return w.prepare(ctx, req, w.prepared.liveDraft(), messages, "")
		}

		return liveBatch{messages: messages}
	}
}

// The fork's session-local $TMPDIR gets its own note. Persistent budgets
// and deadlines have their own messages too. Neither invalidates the
// sandbox fingerprint.
func permissionFingerprint(mode approval.Mode, policy sandbox.Policy, f contextprep.Facts) string {
	var roots []string
	if policy.Mode == sandbox.WorkspaceWrite {
		roots = policy.WritableRoots
	}

	return fingerprint(fmt.Sprintf("%q/%q/%t/%q/%q", mode, f.Sandbox.Mode, f.Sandbox.Network, roots, policy.ReadOnly))
}

func (w *wiring) permissionUpdate(ctx context.Context, req core.Request, mode approval.Mode, f contextprep.Facts) string {
	text := fmt.Sprintf("Current permission mode: %s. This replaces the earlier sandbox guidance.", cmp.Or(mode, approval.ModeWorkspace))
	if f.Sandbox.Mode != "" {
		notes := contextprep.SandboxNotes{Modules: w.modules(req)}
		text += "\n" + notes.Correction(ctx, f)
		text += fmt.Sprintf("\nSandbox network access: %t.", f.Sandbox.Network)
		if mode.Sandbox() == sandbox.WorkspaceWrite && len(f.Sandbox.WritableRoots) == 0 {
			text += "\nNo additional writable roots."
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
	if len(s.early) > 0 {
		_ = os.Remove(forkTempPath(w.l.SessionsDir, req.SessionID))
	}
}

// forkTempNote corrects the prepared context a fork copied from its parent.
const forkTempNote = compaction.ForkNotePrefix + ", with a session of your own: $TMPDIR (%s) is your private scratch directory, writable in every mode, and %s, which the context above names, is your parent's, not yours."

// facts are what the adapters know about the session: its workspace and
// the instruction files in its system prompt, or the ones its system
// prompt leaves out, the shell its commands run in, and the sandbox of its
// permission mode when it starts, with the session's private $TMPDIR.
func (w *wiring) facts(req core.Request, p sandbox.Policy) contextprep.Facts {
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
	if w.e.cfg.Sandbox == nil || p.Mode == sandbox.FullAccess {
		return f
	}
	if _, err := p.Wrap([]string{f.Shell}); err != nil {
		return f // no sandbox on this system: commands ask instead
	}
	f.Sandbox = contextprep.Sandbox{Mode: string(p.Mode), Network: p.Network, TempDir: p.TempDir}
	if p.Mode == sandbox.WorkspaceWrite {
		f.Sandbox.WritableRoots = p.WritableRoots
	}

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
