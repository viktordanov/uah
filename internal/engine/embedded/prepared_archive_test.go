package embedded_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/engine/embedded"
	"github.com/viktordanov/uah/internal/instructions"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/testing/fakellm"
)

// Match setup on every reopen. Reusing the prior prompt would hide a
// lost rule when a formerly readable include can no longer be loaded.
func projectSetup(t *testing.T, e *env, global ...string) (embedded.Config, session.Settings) {
	t.Helper()
	cfg := preparedConfig(e)
	files, err := instructions.Discover(e.Workspace, global, instructions.Options{RootMarkers: []string{}})
	require.NoError(t, err)
	cfg.InstructionScope = instructions.Scope{Root: e.Workspace}
	text, used, _, err := instructions.AssembleForScope(files, 0, &cfg.InstructionScope)
	require.NoError(t, err)
	for _, file := range used {
		cfg.InstructionFiles = append(cfg.InstructionFiles, file.Path)
	}
	cfg.HostPrompt = instructions.HostPrompt("custom", text, "")
	settings := e.settings().WithMode(approval.ModeWorkspace)
	settings.SystemPrompt = cfg.HostPrompt

	return cfg, settings
}

func TestPreparedContextProjectArchive(t *testing.T) {
	t.Parallel()

	e := newEnv(t, fakellm.Reply{Text: "start"}, fakellm.Reply{Text: "unchanged"}, applyPatch(apiPatch)[0], fakellm.Reply{Text: "blocked"}, fakellm.Reply{Text: "again"}, fakellm.Reply{Text: "repaired"})
	global := ruleFile(t, t.TempDir(), "user.md", "private user instructions")
	guide := ruleFile(t, e.Workspace, "guide.md", "archive-only policy")
	ruleFile(t, e.Workspace, "AGENTS.md", "@guide.md")
	cfg, settings := projectSetup(t, e, global)
	s, ev := preparedSession(t, cfg, settings, "")
	send(t, s, ev, "start")
	id := s.ID()
	require.NoError(t, s.Close())
	cfg, settings = projectSetup(t, e, global)
	s, ev = preparedSession(t, cfg, settings, id)
	send(t, s, ev, "same policy")
	require.NoError(t, s.Close())
	journal := filepath.Join(e.StateDir, "sessions", id+".session.jsonl")
	raw, err := os.ReadFile(journal)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "private user instructions")
	assert.Equal(t, 1, bytes.Count(raw, []byte("archive-only policy")))

	require.NoError(t, os.Remove(guide))
	cfg, settings = projectSetup(t, e, global)
	s, ev = preparedSession(t, cfg, settings, id)
	send(t, s, ev, "add api/new.go")
	assert.NoFileExists(t, filepath.Join(e.Workspace, "api/new.go"))
	require.NoError(t, s.Close())
	cfg, settings = projectSetup(t, e, global)
	s, ev = preparedSession(t, cfg, settings, id)
	send(t, s, ev, "again")
	ruleFile(t, e.Workspace, "guide.md", "archive-only policy")
	send(t, s, ev, "repair")

	req := e.llm.Requests()
	require.Len(t, req, 6)
	for _, r := range req[:2] {
		assert.Contains(t, r.System, "archive-only policy")
		assert.Contains(t, r.System, "private user instructions")
		assert.NotContains(t, strings.Join(r.DeveloperTexts, "\n"), "archive-only policy")
	}
	assert.NotContains(t, req[2].System, "archive-only policy")
	text := strings.Join(req[2].DeveloperTexts, "\n")
	assert.Equal(t, 1, strings.Count(text, "archive-only policy"))
	assert.NotContains(t, text, "private user instructions")
	assert.Greater(t, strings.Index(text, "Could not refresh the workspace instructions. Keep the last known rules."), strings.Index(text, "archive-only policy"))
	assert.Contains(t, strings.Join(req[3].ToolOutputs, "\n"), "could not check the instructions")
	assert.Equal(t, req[2].DeveloperTexts, req[4].DeveloperTexts)
	repaired := strings.Join(req[5].DeveloperTexts, "\n")
	assert.Contains(t, repaired, "checked successfully")
	assert.Equal(t, 1, strings.Count(repaired, "archive-only policy"))
}

const unavailableProject = "No verified copy of the workspace instructions is available."

func TestPreparedContextProjectArchiveFailedClear(t *testing.T) {
	t.Parallel()

	for _, when := range []string{"reopen", "idle", "live"} {
		t.Run(when, func(t *testing.T) {
			gate := make(chan struct{})
			finish := sync.OnceFunc(func() { close(gate) })
			defer finish()
			ok := fakellm.Reply{Text: "ok"}
			second := ok
			if when == "live" {
				second = waitingTool(gate)
			}
			e := newEnv(t, ok, second, ok, ok, ok)
			global := ruleFile(t, t.TempDir(), "user.md", "private user instructions")
			ruleFile(t, e.Workspace, "AGENTS.md", "@guide.md")
			guide := ruleFile(t, e.Workspace, "guide.md", "archived workspace policy")
			cfg, settings := projectSetup(t, e, global)
			s, ev := preparedSession(t, cfg, settings, "")
			send(t, s, ev, "start")
			id := s.ID()
			if when == "live" {
				_, err := s.Submit("second")
				require.NoError(t, err)
				waitSeen(t, e.llm, 2)
			}
			require.NoError(t, os.Remove(guide))
			if when == "reopen" {
				require.NoError(t, s.Close())
				cfg, settings = projectSetup(t, e, global)
				s, ev = preparedSession(t, cfg, settings, id)
			}
			require.NoError(t, s.Clear())
			if when == "live" {
				finish()
				ev.finished()
				ev.idle()
			} else {
				send(t, s, ev, "after clear")
			}
			require.NoError(t, s.Close())
			cfg, settings = projectSetup(t, e, global)
			s, ev = preparedSession(t, cfg, settings, id)
			send(t, s, ev, "after reopen")
			ruleFile(t, e.Workspace, "guide.md", "archived workspace policy")
			send(t, s, ev, "after repair")

			req := e.llm.Requests()
			require.GreaterOrEqual(t, len(req), 4)
			assert.NotContains(t, req[len(req)-2].System, "archived workspace policy")
			if when == "reopen" {
				assert.NotContains(t, req[len(req)-3].System, "archived workspace policy")
			}
			for _, r := range req[len(req)-3 : len(req)-1] {
				text := strings.Join(r.DeveloperTexts, "\n")
				assert.NotContains(t, text, unavailableProject)
				assert.NotContains(t, text, "private user instructions")
				assert.Contains(t, text, "Keep the last known rules")
				assert.Equal(t, 1, strings.Count(text, "archived workspace policy"))
				assert.Greater(t, strings.Index(text, "Keep the last known rules"), strings.Index(text, "archived workspace policy"))
			}
			repaired := strings.Join(req[len(req)-1].DeveloperTexts, "\n")
			assert.Contains(t, repaired, "checked successfully")
			assert.Equal(t, 1, strings.Count(repaired, "archived workspace policy"))
		})
	}
}

func TestPreparedContextProjectArchiveBarriers(t *testing.T) {
	t.Parallel()

	for _, name := range []string{
		"legacy", "damaged", "wrong baseline", "moved", "replaced", "stale scope", "opt out", "replacement prompt", "disable preparation", "removed", "superseded",
		"damaged clear", "moved clear", "replaced clear", "stale scope clear", "opt out clear", "replacement prompt clear",
	} {
		t.Run(name, func(t *testing.T) {
			action, clearPending := strings.CutSuffix(name, " clear")
			ok := fakellm.Reply{Text: "ok"}
			e := newEnv(t, ok, ok, ok, ok)
			e.Workspace = filepath.Join(t.TempDir(), "workspace")
			root := ruleFile(t, e.Workspace, "AGENTS.md", "@guide.md")
			guide := ruleFile(t, e.Workspace, "guide.md", "earlier-only instructions")
			cfg, settings := projectSetup(t, e)
			prior := cfg.InstructionScope.Bind(e.Workspace)
			s, ev := preparedSession(t, cfg, settings, "")
			send(t, s, ev, "start")
			id := s.ID()
			require.NoError(t, s.Close())
			require.NoError(t, os.Remove(guide))

			switch action {
			case "legacy", "damaged", "wrong baseline":
				journal := filepath.Join(e.StateDir, "sessions", id+".session.jsonl")
				data, err := os.ReadFile(journal)
				require.NoError(t, err)
				require.Contains(t, string(data), "uah-discovery-on:project-v1:")
				switch action {
				case "legacy":
					data = bytes.Replace(data, []byte("uah-discovery-on:project-v1:"), []byte("uah-discovery-on:"), 1)
					data = bytes.Replace(data, []byte("earlier-only instructions"), nil, 1)
				case "damaged":
					data = bytes.Replace(data, []byte("earlier-only instructions"), []byte("forged instructions"), 1)
				case "wrong baseline":
					data = bytes.Replace(data, []byte("uah-context-v1:"), []byte("uah-context-v1:other-"), 1)
				}
				require.NoError(t, os.WriteFile(journal, data, 0o600))
			case "moved", "replaced", "stale scope":
				if action == "moved" {
					e.Workspace = t.TempDir()
				} else {
					require.NoError(t, os.Rename(e.Workspace, e.Workspace+"-old"))
				}
				ruleFile(t, e.Workspace, "AGENTS.md", "@missing.md")
			default:
				if action == "removed" {
					require.NoError(t, os.Remove(root))
				}
				if action == "superseded" {
					ruleFile(t, e.Workspace, "guide.md", "newer instructions")
				}
				cfg, settings = projectSetup(t, e)
				cfg.InstructionsOff = action == "opt out"
				cfg.ContextPreparation = action != "disable preparation"
				if action == "replacement prompt" {
					settings.SystemPrompt = "replacement"
				}
				s, ev = preparedSession(t, cfg, settings, id)
				if clearPending {
					require.NoError(t, s.Clear())
				}
				send(t, s, ev, "boundary")
				assert.NotContains(t, strings.Join(e.llm.Requests()[1].DeveloperTexts, "\n"), "earlier-only instructions")
				clearPending = false
				require.NoError(t, s.Close())
				if action == "superseded" {
					require.NoError(t, os.Remove(guide))
				}
				ruleFile(t, e.Workspace, "AGENTS.md", "@guide.md")
			}

			cfg, settings = projectSetup(t, e)
			if action == "stale scope" {
				cfg.InstructionScope = prior
			}
			s, ev = preparedSession(t, cfg, settings, id)
			if clearPending {
				require.NoError(t, s.Clear())
			}
			send(t, s, ev, "resume")
			send(t, s, ev, "continue")
			req := e.llm.Requests()
			latest := req[len(req)-1]
			assert.Equal(t, req[len(req)-2].DeveloperTexts, latest.DeveloperTexts)
			text := strings.Join(latest.DeveloperTexts, "\n")
			assert.NotContains(t, text, "earlier-only instructions")
			assert.NotContains(t, text, "forged instructions")
			switch action {
			case "removed":
				assert.Contains(t, text, "No project instruction files currently apply")
			case "superseded":
				assert.Equal(t, 1, strings.Count(text, "newer instructions"))
			default:
				assert.Contains(t, text, unavailableProject)
			}
		})
	}
}

func TestPreparedContextProjectArchiveHistory(t *testing.T) {
	t.Parallel()

	for _, action := range []string{"idle clear", "live clear", "changed live clear", "same host", "rewind", "compact before", "compact after"} {
		t.Run(action, func(t *testing.T) {
			gate := make(chan struct{})
			finish := sync.OnceFunc(func() { close(gate) })
			defer finish()
			ok := fakellm.Reply{Text: "ok"}
			second := ok
			if strings.Contains(action, "live") {
				second = waitingTool(gate)
			}
			e := newEnv(t, ok, second, ok, ok, ok, ok)
			ruleFile(t, e.Workspace, "AGENTS.md", "@guide.md")
			guide := ruleFile(t, e.Workspace, "guide.md", "original policy")
			cfg, settings := projectSetup(t, e)
			s, ev := preparedSession(t, cfg, settings, "")
			first := send(t, s, ev, "start")
			id := s.ID()
			switch action {
			case "same host":
				require.NoError(t, os.Remove(guide))
				send(t, s, ev, "recheck")
			case "rewind":
				require.NoError(t, s.Rewind(first))
			case "compact before":
				require.NoError(t, s.Compact())
				send(t, s, ev, "compact now")
			case "idle clear":
				require.NoError(t, s.Clear())
				send(t, s, ev, "clear now")
			case "live clear", "changed live clear":
				_, err := s.Submit("second")
				require.NoError(t, err)
				waitSeen(t, e.llm, 2)
				if action == "changed live clear" {
					ruleFile(t, e.Workspace, "guide.md", "current policy")
				}
				require.NoError(t, s.Clear())
				finish()
				ev.finished()
				ev.idle()
			}
			require.NoError(t, s.Close())
			for _, r := range e.llm.Requests() {
				assert.NotContains(t, strings.Join(r.DeveloperTexts, "\n"), "original policy")
			}
			if action != "same host" {
				require.NoError(t, os.Remove(guide))
			}
			cfg, settings = projectSetup(t, e)
			s, ev = preparedSession(t, cfg, settings, id)
			send(t, s, ev, "after reopen")
			if action == "compact after" {
				require.NoError(t, s.Compact())
				send(t, s, ev, "continue")
			}
			req := e.llm.Requests()
			text := strings.Join(req[len(req)-1].DeveloperTexts, "\n")
			switch action {
			case "live clear":
				// This new baseline had no matching opening control.
				assert.NotContains(t, text, "original policy")
				assert.Contains(t, text, unavailableProject)
			case "changed live clear":
				assert.NotContains(t, text, "original policy")
				assert.Equal(t, 1, strings.Count(text, "current policy"))
			default:
				assert.Equal(t, 1, strings.Count(text, "original policy"))
				assert.Contains(t, text, "Keep the last known rules")
			}
		})
	}
}
