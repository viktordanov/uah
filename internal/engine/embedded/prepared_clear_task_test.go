package embedded_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/instructions"
	"github.com/viktordanov/uah/testing/fakellm"
)

func TestPreparedContextLiveClearTask(t *testing.T) {
	t.Parallel()

	for _, action := range []string{"unchanged", "updated", "removed", "created on resume", "unreadable", "unreadable alias", "unreadable then removed", "rewind"} {
		t.Run(action, func(t *testing.T) {
			response := make(chan struct{})
			finish := sync.OnceFunc(func() { close(response) })
			defer finish()
			e := newEnv(t, waitingTool(response), fakellm.Reply{Text: "done"}, fakellm.Reply{Text: "again"})
			path := ruleFile(t, e.Workspace, "api/AGENTS.md", "original policy")
			if action == "created on resume" {
				require.NoError(t, os.Remove(path))
			}
			ruleFile(t, e.Workspace, "docs/AGENTS.md", "obsolete policy")
			cfg, armSteer, waitSteer, resumeSteer := gatedProbe(t, e)
			defer resumeSteer()
			armClear, waitClear, resumeClear := gateProbe(t, &cfg)
			defer resumeClear()
			settings := e.settings().WithMode(approval.ModeWorkspace)
			s, ev := openInteractivePrepared(t, cfg, settings)
			_, err := s.Submit("read docs/item.md")
			require.NoError(t, err)
			waitSeen(t, e.llm, 1)
			ev.until("first turn", isA[core.TurnStarted])
			armSteer()
			task := "read api/item.go"
			if action == "unreadable alias" {
				if _, err := os.Stat(filepath.Join(e.Workspace, "API", "AGENTS.md")); err == nil {
					task = "read **API/item.go**"
				}
			}
			if action == "rewind" {
				ruleFile(t, e.Workspace, "client/AGENTS.md", "other task rule")
				task += " and client/main.go"
			}
			steer, err := s.SteerNow(task)
			require.NoError(t, err)
			waitSteer()
			require.NoError(t, s.Clear())
			finish()
			ev.until("tool-result turn", isA[core.TurnStarted])
			armClear()
			resumeSteer()
			waitClear()
			ev.until("pending steer turn", isA[core.TurnStarted])
			switch action {
			case "updated":
				ruleFile(t, e.Workspace, "api/AGENTS.md", "replacement policy")
			case "unreadable", "unreadable alias", "unreadable then removed":
				ruleFile(t, e.Workspace, "api/AGENTS.md", "\xff")
			case "removed":
				require.NoError(t, os.Remove(path))
			}
			resumeClear()
			require.Equal(t, core.StatusOK, ev.finished().Status)
			ev.idle()
			if action == "rewind" {
				require.NoError(t, s.Rewind(steer.ID))
			}
			id := s.ID()
			require.NoError(t, s.Close())
			if action == "created on resume" {
				ruleFile(t, e.Workspace, "api/AGENTS.md", "new guidance")
			}
			if action == "unreadable then removed" {
				require.NoError(t, os.Remove(path))
			}
			s, ev = preparedSession(t, cfg, settings, id)
			send(t, s, ev, "again")
			req := e.llm.Requests()
			require.Len(t, req, 3)
			assert.Equal(t, []string{task}, req[1].UserTexts)
			if action == "rewind" {
				assert.Contains(t, strings.Join(req[1].DeveloperTexts, "\n"), "other task rule")
				assert.Contains(t, strings.Join(req[1].DeveloperTexts, "\n"), "original policy")
				assert.Equal(t, []string{"again"}, req[2].UserTexts)
				assert.Len(t, req[2].DeveloperTexts, 1)
				notes := strings.Join(req[2].DeveloperTexts, "\n")
				assert.Contains(t, notes, "uah prepared this")
				assert.NotContains(t, notes, "original policy")
				assert.NotContains(t, notes, "other task rule")
				assert.NotContains(t, notes, "obsolete policy")
				return
			}
			if action == "created on resume" {
				assert.NotContains(t, strings.Join(req[1].DeveloperTexts, "\n"), "new guidance")
				assert.Contains(t, strings.Join(req[2].DeveloperTexts, "\n"), "new guidance")
			}
			if strings.HasPrefix(action, "unreadable") {
				assert.Contains(t, strings.Join(req[1].DeveloperTexts, "\n"), "Could not check task instructions")
				last := strings.Join(req[2].DeveloperTexts, "\n")
				assert.Equal(t, action == "unreadable then removed", strings.Contains(last, "no longer applies"))
			}
			for _, r := range req[1:] {
				notes := strings.Join(r.DeveloperTexts, "\n")
				assert.NotContains(t, notes, "obsolete policy")
				assert.Equal(t, action == "unchanged" || strings.HasPrefix(action, "unreadable"), strings.Count(notes, "original policy") == 1)
				assert.Equal(t, action == "updated", strings.Count(notes, "replacement policy") == 1)
				assert.LessOrEqual(t, strings.Count(notes, "policy"), 1)
			}
		})
	}
}

func TestPreparedContextAliasHeading(t *testing.T) {
	t.Parallel()

	for _, heading := range []string{"single", "workspace", "project"} {
		t.Run(heading, func(t *testing.T) { checkAliasHeading(t, heading) })
	}
}

func checkAliasHeading(t *testing.T, heading string) {
	e := newEnv(t, fakellm.Reply{Text: "one"}, fakellm.Reply{Text: "two"}, fakellm.Reply{Text: "three"})
	ruleFile(t, e.Workspace, "AGENTS.md", "@guide.md\n@guide.md")
	ruleFile(t, e.Workspace, "guide.md", "original policy")
	alias := filepath.Join(t.TempDir(), "alias")
	require.NoError(t, os.Symlink(e.Workspace, alias))
	cfg := preparedConfig(e)
	cfg.Sandbox.Workspace = alias
	cfg.InstructionScope.Root = e.Workspace
	display := alias
	if heading != "single" {
		project := filepath.Join(t.TempDir(), "project")
		require.NoError(t, os.Symlink(e.Workspace, project))
		cfg.InstructionScope.Root = project
		if heading == "project" {
			display = project
		}
	}
	file := filepath.Join(display, "AGENTS.md")
	cfg.InstructionFiles = []string{file}
	assembled, _, _, err := instructions.Assemble([]instructions.File{{Path: file}}, 0)
	require.NoError(t, err)
	cfg.HostPrompt = instructions.HostPrompt("custom", assembled, "")
	settings := e.settings().WithMode(approval.ModeWorkspace)
	settings.Workspace, settings.SystemPrompt = alias, cfg.HostPrompt
	s, ev := preparedSession(t, cfg, settings, "")
	send(t, s, ev, "first")
	require.NoError(t, s.Clear())
	send(t, s, ev, "after clear")
	ruleFile(t, e.Workspace, "guide.md", "changed policy")
	send(t, s, ev, "refresh")
	req := e.llm.Requests()
	require.Len(t, req, 3)
	for _, r := range req {
		assert.NotContains(t, strings.Join(r.DeveloperTexts, "\n"), "original policy")
	}
	assert.Equal(t, 1, strings.Count(strings.Join(req[2].DeveloperTexts, "\n"), "changed policy"))
}

func TestPreparedContextReplayedHost(t *testing.T) {
	t.Parallel()

	e := newEnv(t, fakellm.Reply{Text: "one"}, fakellm.Reply{Text: "two"}, fakellm.Reply{Text: "three"})
	cfg := preparedConfig(e)
	file := ruleFile(t, e.Workspace, "AGENTS.md", "initial project")
	cfg.InstructionFiles = []string{file}
	cfg.HostPrompt = instructions.HostPrompt("custom", "## "+file+"\n\ninitial project", "")
	settings := e.settings().WithMode(approval.ModeWorkspace)
	settings.SystemPrompt = cfg.HostPrompt
	s, ev := preparedSession(t, cfg, settings, "")
	send(t, s, ev, "first")
	id := s.ID()
	require.NoError(t, s.Close())
	ruleFile(t, e.Workspace, "AGENTS.md", "intervening project")
	cfg.HostPrompt = instructions.HostPrompt("custom", "## "+file+"\n\nintervening project", "")
	settings.SystemPrompt = cfg.HostPrompt
	s, ev = preparedSession(t, cfg, settings, id)
	ruleFile(t, e.Workspace, "AGENTS.md", "initial project")
	send(t, s, ev, "changed prompt")
	require.NoError(t, s.Close())
	s, ev = preparedSession(t, cfg, settings, id)
	send(t, s, ev, "again")
	req := e.llm.Requests()
	require.Len(t, req, 3)
	assert.NotContains(t, strings.Join(req[0].DeveloperTexts, "\n"), "initial project")
	for _, r := range req[1:] {
		assert.Equal(t, 1, strings.Count(strings.Join(r.DeveloperTexts, "\n"), "initial project"))
	}
}

// The coordinator has logged the new run's task and built its request,
// but no provider has seen it. Let a clear replace the pending summary.
func TestPreparedContextStartupClear(t *testing.T) {
	t.Parallel()

	for _, action := range []string{"unchanged", "updated", "created on resume", "second steer"} {
		t.Run(action, func(t *testing.T) {
			entered, release := make(chan struct{}), make(chan struct{})
			finish := sync.OnceFunc(func() { close(release) })
			defer finish()
			e := newEnv(t, fakellm.Reply{Text: "before"}, fakellm.Reply{Text: "done"}, fakellm.Reply{Text: "again"})
			cfg := preparedConfig(e)
			cfg.BeforeCompact = func(ctx context.Context, _ string, _ compaction.Trigger) error {
				close(entered)
				select {
				case <-release:
					return errors.New("stop summary")
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			previous := ruleFile(t, e.Workspace, "old/AGENTS.md", "retired guidance")
			settings := e.settings().WithMode(approval.ModeWorkspace)
			s, ev := preparedSession(t, cfg, settings, "")
			send(t, s, ev, "read old/item.go")
			require.NoError(t, os.Remove(previous))
			if action != "created on resume" {
				ruleFile(t, e.Workspace, "api/AGENTS.md", "earlier guidance")
			}
			require.NoError(t, s.Compact())
			_, err := s.Submit("read api/item.go")
			require.NoError(t, err)
			ev.until("manual compaction", isA[engine.CompactionStarted])
			<-entered
			if action == "updated" {
				ruleFile(t, e.Workspace, "api/AGENTS.md", "revised guidance")
			}
			require.NoError(t, s.Clear())
			users := []string{"read api/item.go"}
			if action == "second steer" {
				_, err = s.SteerNow("then test api/code.go")
				require.NoError(t, err)
				users = append(users, "then test api/code.go")
				// The manual compaction can announce itself before turn one.
				// Wait for the turn containing the steer before releasing it.
				ev.until("turn after steer", func(event core.Event) bool {
					start, ok := event.(core.TurnStarted)
					return ok && start.Turn > 1
				})
			}
			settings = settings.WithMode(approval.ModeReadOnly)
			_, err = s.SetSettings(settings)
			require.NoError(t, err)
			finish()
			require.Equal(t, core.StatusOK, ev.finished().Status)
			ev.idle()
			id := s.ID()
			require.NoError(t, s.Close())
			if action == "created on resume" {
				ruleFile(t, e.Workspace, "api/AGENTS.md", "new guidance")
			}
			s, ev = preparedSession(t, cfg, settings, id)
			send(t, s, ev, "continue")
			req := e.llm.Requests()
			require.Len(t, req, 3)
			assert.Equal(t, users, req[1].UserTexts)
			notes := strings.Join(req[1].DeveloperTexts, "\n")
			assert.Greater(t, strings.Index(notes, "Current permission mode: read-only."), strings.Index(notes, "</context_preparation>"))
			for i, r := range req[1:] {
				notes := strings.Join(r.DeveloperTexts, "\n")
				assert.NotContains(t, notes, "retired guidance")
				assert.Equal(t, action == "updated", strings.Count(notes, "revised guidance") == 1)
				assert.Equal(t, action == "unchanged" || action == "second steer", strings.Count(notes, "earlier guidance") == 1)
				assert.Equal(t, i == 1 && action == "created on resume", strings.Count(notes, "new guidance") == 1)
			}
		})
	}
}

// An accepted steer cancels an active request. Its own text need not
// repeat the path from the startup task that still needs a response.
func TestPreparedContextStartupCanceled(t *testing.T) {
	t.Parallel()

	response := make(chan struct{})
	defer close(response)
	e := newEnv(t, fakellm.Reply{Text: "superseded", Gate: response}, fakellm.Reply{Text: "done"})
	ruleFile(t, e.Workspace, "api/AGENTS.md", "original policy")
	cfg, armSteer, waitSteer, resumeSteer := gatedProbe(t, e)
	defer resumeSteer()
	armClear, waitClear, resumeClear := gateProbe(t, &cfg)
	defer resumeClear()
	s, ev := openInteractivePrepared(t, cfg, e.settings().WithMode(approval.ModeWorkspace))
	_, err := s.Submit("read api/item.go")
	require.NoError(t, err)
	waitSeen(t, e.llm, 1)
	ev.until("first turn", isA[core.TurnStarted])
	armSteer()
	_, err = s.SteerNow("check tests too")
	require.NoError(t, err)
	waitSteer()
	require.NoError(t, s.Clear())
	armClear()
	resumeSteer()
	waitClear()
	ev.until("pending steer turn", isA[core.TurnStarted])
	ruleFile(t, e.Workspace, "api/AGENTS.md", "replacement policy")
	resumeClear()
	require.Equal(t, core.StatusOK, ev.finished().Status)
	ev.idle()
	req := e.llm.Requests()
	require.Len(t, req, 2)
	assert.Equal(t, []string{"read api/item.go", "check tests too"}, req[1].UserTexts)
	notes := strings.Join(req[1].DeveloperTexts, "\n")
	assert.Equal(t, 1, strings.Count(notes, "replacement policy"))
	assert.NotContains(t, notes, "original policy")
}

// A clear alone lets an active provider finish. If a steer subsequently
// cancels it, the replacement request owes the original task an answer.
func TestPreparedContextClearThenCancel(t *testing.T) {
	t.Parallel()

	for _, action := range []string{"updated", "unreadable", "created on resume", "answered"} {
		t.Run(action, func(t *testing.T) {
			gate := make(chan struct{})
			finish := sync.OnceFunc(func() { close(gate) })
			defer finish()
			first := fakellm.Reply{Text: "superseded", Gate: gate}
			if action == "answered" {
				first = fakellm.Reply{Commands: []string{"echo live"}, Gate: gate}
			}
			e := newEnv(t, first, fakellm.Reply{Text: "done"}, fakellm.Reply{Text: "resumed"})
			cfg := preparedConfig(e)
			settings := e.settings().WithMode(approval.ModeWorkspace)
			s, ev := preparedSession(t, cfg, settings, "")
			if action != "created on resume" {
				ruleFile(t, e.Workspace, "api/AGENTS.md", "original policy")
			}
			_, err := s.Submit("read api/item.go")
			require.NoError(t, err)
			waitSeen(t, e.llm, 1)
			require.NoError(t, s.Clear())
			switch action {
			case "updated":
				ruleFile(t, e.Workspace, "api/AGENTS.md", "updated policy")
			case "unreadable":
				ruleFile(t, e.Workspace, "api/AGENTS.md", "\xff")
			}
			if action == "answered" {
				finish()
			} else {
				_, err = s.SteerNow("check tests too")
				require.NoError(t, err)
			}
			require.Equal(t, core.StatusOK, ev.finished().Status)
			ev.idle()
			id := s.ID()
			require.NoError(t, s.Close())
			ruleFile(t, e.Workspace, "api/AGENTS.md", "new policy on resume")
			s, ev = preparedSession(t, cfg, settings, id)
			send(t, s, ev, "again")
			req := e.llm.Requests()
			require.Len(t, req, 3)
			notes := strings.Join(req[1].DeveloperTexts, "\n")
			later := strings.Join(req[2].DeveloperTexts, "\n")
			if action == "answered" {
				assert.NotContains(t, req[1].UserTexts, "read api/item.go")
				assert.NotContains(t, notes+later, "original policy")
				assert.NotContains(t, later, "new policy on resume")
				return
			}
			assert.Equal(t, []string{"read api/item.go", "check tests too"}, req[1].UserTexts)
			assert.Equal(t, 1, strings.Count(later, "new policy on resume"))
			assert.Equal(t, action == "updated", strings.Count(notes, "updated policy") == 1)
			assert.Equal(t, action == "unreadable", strings.Contains(notes, "Could not check task instructions"))
			assert.Equal(t, action == "unreadable", strings.Count(notes, "original policy") == 1)
		})
	}
}
