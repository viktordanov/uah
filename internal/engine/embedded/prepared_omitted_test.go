package embedded_test

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/contextprep"
	"github.com/viktordanov/uah/internal/engine/embedded"
	"github.com/viktordanov/uah/internal/instructions"
	"github.com/viktordanov/uah/testing/fakellm"
)

// The second include contributes to the trusted version even when the
// prompt only shows a notice. A hard-linked include can also resolve
// different descendants through its second spelling.
func omittedProject(t *testing.T, e *env, alias bool) string {
	t.Helper()
	if alias {
		ruleFile(t, e.Workspace, "AGENTS.md", "@one/guide.md\n@two/guide.md")
		guide := ruleFile(t, e.Workspace, "one/guide.md", "@policy.md")
		ruleFile(t, e.Workspace, "one/policy.md", "visible rule")
		path := ruleFile(t, e.Workspace, "two/policy.md", "hidden original")
		require.NoError(t, os.Link(guide, filepath.Join(e.Workspace, "two/guide.md")))
		return path
	}
	ruleFile(t, e.Workspace, "AGENTS.md", "@large.md\n@guide.md")
	ruleFile(t, e.Workspace, "large.md", strings.Repeat("x", instructions.MaxIncludeBytes))
	ruleFile(t, e.Workspace, "guide.md", "@policy.md")

	return ruleFile(t, e.Workspace, "policy.md", "hidden original")
}

func TestPatchRulesWorkspaceOmittedInCall(t *testing.T) {
	for _, action := range []string{"host", "developer", "alias", "over-budget alias", "approved", "missing digest"} {
		t.Run(action, func(t *testing.T) {
			first, second, third := make(chan struct{}), make(chan struct{}), make(chan struct{})
			request := sync.OnceFunc(func() { close(first) })
			again := sync.OnceFunc(func() { close(second) })
			retry := sync.OnceFunc(func() { close(third) })
			defer request()
			defer again()
			defer retry()
			a := applyPatch(apiPatch)[0]
			b, c := a, a
			a.Gate, b.Gate, c.Gate = first, second, third
			e := newEnv(t, a, b, c, fakellm.Reply{Text: "done"})
			path := omittedProject(t, e, action == "alias" || action == "over-budget alias")
			if action == "over-budget alias" {
				ruleFile(t, e.Workspace, "large.md", strings.Repeat("x", instructions.MaxIncludeBytes))
				ruleFile(t, e.Workspace, "AGENTS.md", "@one/guide.md\n@large.md\n@two/guide.md")
			}
			change := func(version string) {
				assert.NoError(t, os.WriteFile(path, []byte("hidden "+version), 0o600))
			}
			if action == "approved" {
				embedded.BeforePatchWrite(t, sync.OnceFunc(func() { change("second") }))
			}
			cfg, settings := projectSetup(t, e)
			if action == "missing digest" {
				require.NoError(t, os.Remove(path))
			}
			if action == "developer" {
				cfg, settings = preparedConfig(e), e.settings().WithMode(approval.ModeWorkspace)
			}
			s, ev := preparedSession(t, cfg, settings, "")
			_, err := s.Submit("add a file")
			require.NoError(t, err)
			waitSeen(t, e.llm, 1)
			if action != "approved" {
				change("second")
			}
			request()
			waitSeen(t, e.llm, 2)
			target := filepath.Join(e.Workspace, "api/new.go")
			assert.NoFileExists(t, target)
			change("third")
			again()
			waitSeen(t, e.llm, 3)
			assert.NoFileExists(t, target)
			retry()
			ev.finished()
			ev.idle()
			require.FileExists(t, target)
			req := e.llm.Requests()
			require.Len(t, req, 4)
			results := req[3].ToolOutputs
			require.Len(t, results, 3)
			if action == "approved" {
				assert.Contains(t, results[0], "Instructions changed")
			} else {
				assert.True(t, strings.Contains(results[0], "apply_patch paused"))
			}
			assert.True(t, strings.Contains(results[1], "apply_patch paused"))
			assert.False(t, results[0] == results[1], "two revisions must have distinct notices")
			assert.NotContains(t, results[2], "paused")
			if action == "alias" {
				// With room to expand both links, the second local policy
				// must be visible at startup and after each change.
				assert.Contains(t, req[0].System, "hidden original")
				assert.Contains(t, results[0], "hidden second")
				assert.Contains(t, results[1], "hidden third")
				return
			}
			for _, r := range req {
				text := r.System + strings.Join(r.DeveloperTexts, "") + strings.Join(r.ToolOutputs, "")
				assert.False(t, strings.Contains(text, "hidden "))
			}
		})
	}
}

func workspaceUpdates(texts []string) []string {
	var updates []string
	for _, text := range texts {
		if contextprep.Topic(text) == contextprep.InstructionsTopic {
			updates = append(updates, text)
		}
	}

	return updates
}

func TestPreparedContextWorkspaceOmittedBeforeSubmit(t *testing.T) {
	t.Parallel()

	for _, action := range []string{"same host", "rebuilt", "without host", "archive", "idle clear"} {
		t.Run(action, func(t *testing.T) {
			ok := fakellm.Reply{Text: "ok"}
			e := newEnv(t, ok, ok, ok, ok, ok)
			path := omittedProject(t, e, false)
			cfg, settings := projectSetup(t, e)
			if action == "without host" {
				cfg, settings = preparedConfig(e), e.settings().WithMode(approval.ModeWorkspace)
			}
			s, ev := preparedSession(t, cfg, settings, "")
			send(t, s, ev, "start")
			id := s.ID()
			require.NoError(t, s.Close())
			if action == "archive" {
				require.NoError(t, os.Remove(path))
				cfg, settings = projectSetup(t, e)
				// No verification is possible. Simulate a changed prompt.
				cfg.HostPrompt, settings.SystemPrompt = "base", "base"
				cfg.InstructionFiles = nil
				s, ev = preparedSession(t, cfg, settings, id)
				send(t, s, ev, "unreadable")
				require.NoError(t, s.Close())
			}
			require.NoError(t, os.WriteFile(path, []byte("hidden replacement"), 0o600))
			if action == "rebuilt" {
				cfg, settings = projectSetup(t, e)
			}
			s, ev = preparedSession(t, cfg, settings, id)
			if action == "idle clear" {
				require.NoError(t, s.Clear())
			}
			send(t, s, ev, "refresh")
			send(t, s, ev, "unchanged")
			req := e.llm.Requests()
			n := len(req)
			before := workspaceUpdates(req[n-3].DeveloperTexts)
			updated := workspaceUpdates(req[n-2].DeveloperTexts)
			require.Equal(t, len(before)+1, len(updated))
			if len(before) > 0 {
				assert.False(t, before[len(before)-1] == updated[len(updated)-1], "the new source must supersede the archived or recorded version")
			}
			assert.Equal(t, updated, workspaceUpdates(req[n-1].DeveloperTexts))
			assert.False(t, strings.Contains(strings.Join(updated, ""), "hidden "))
		})
	}
}

func TestPreparedContextWorkspaceOmittedLiveClear(t *testing.T) {
	t.Parallel()

	gate := make(chan struct{})
	release := sync.OnceFunc(func() { close(gate) })
	defer release()
	ok := fakellm.Reply{Text: "ok"}
	e := newEnv(t, waitingTool(gate), ok, ok, ok)
	path := omittedProject(t, e, false)
	cfg, settings := projectSetup(t, e)
	s, ev := preparedSession(t, cfg, settings, "")
	_, err := s.Submit("start")
	require.NoError(t, err)
	waitSeen(t, e.llm, 1)
	require.NoError(t, os.WriteFile(path, []byte("hidden replacement"), 0o600))
	require.NoError(t, s.Clear())
	release()
	ev.finished()
	ev.idle()
	id := s.ID()
	require.NoError(t, s.Close())
	cfg, settings = projectSetup(t, e)
	s, ev = preparedSession(t, cfg, settings, id)
	send(t, s, ev, "resume")
	req := e.llm.Requests()
	require.Len(t, req, 3)
	assert.Empty(t, workspaceUpdates(req[0].DeveloperTexts))
	require.Len(t, workspaceUpdates(req[1].DeveloperTexts), 1)
	assert.Equal(t, workspaceUpdates(req[1].DeveloperTexts), workspaceUpdates(req[2].DeveloperTexts))
}

func TestPreparedContextWorkspaceOmittedFirstSubmit(t *testing.T) {
	t.Parallel()

	for _, action := range []string{"still omitted", "now visible"} {
		t.Run(action, func(t *testing.T) {
			ok := fakellm.Reply{Text: "ok"}
			e := newEnv(t, ok, ok, ok)
			path := omittedProject(t, e, false)
			cfg, settings := projectSetup(t, e)
			require.NoError(t, os.WriteFile(path, []byte("edited before first submit"), 0o600))
			if action == "now visible" {
				ruleFile(t, e.Workspace, "large.md", "short")
			}
			s, ev := preparedSession(t, cfg, settings, "")
			send(t, s, ev, "start")
			send(t, s, ev, "unchanged")
			require.NoError(t, os.WriteFile(path, []byte("edited after first submit"), 0o600))
			send(t, s, ev, "updated")
			req := e.llm.Requests()
			require.Len(t, req, 3)
			assert.False(t, strings.Contains(req[0].System, "edited before first submit"))
			before := workspaceUpdates(req[0].DeveloperTexts)
			if action == "now visible" {
				require.Len(t, before, 1)
				assert.Contains(t, before[0], "edited before first submit")
			} else {
				assert.Empty(t, before)
			}
			assert.Equal(t, before, workspaceUpdates(req[1].DeveloperTexts))
			latest := workspaceUpdates(req[2].DeveloperTexts)
			require.Equal(t, len(before)+1, len(latest))
			assert.Equal(t, action == "now visible", strings.Contains(latest[len(latest)-1], "edited after first submit"))
		})
	}
}
