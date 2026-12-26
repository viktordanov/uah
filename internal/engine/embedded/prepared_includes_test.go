package embedded_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/engine/embedded"
	"github.com/viktordanov/uah/internal/instructions"
	"github.com/viktordanov/uah/testing/fakellm"
)

func TestPreparedContextSharedIncludes(t *testing.T) {
	t.Parallel()

	e := newEnv(t, fakellm.Reply{Text: "one"}, fakellm.Reply{Text: "two"}, fakellm.Reply{Text: "three"})
	cfg := preparedConfig(e)
	root := e.Workspace
	ws := filepath.Join(root, "api")
	ruleFile(t, root, "ROOT", "marker")
	ruleFile(t, root, "AGENTS.md", "root instructions\n@guide.md\n@api/AGENTS.md")
	ruleFile(t, root, "guide.md", "old shared policy")
	ruleFile(t, root, "api/AGENTS.md", "@../guide.md\n@../AGENTS.md\nspecific guidance")
	files, err := instructions.Discover(ws, nil, instructions.Options{RootMarkers: []string{"ROOT"}})
	require.NoError(t, err)
	cfg.InstructionScope = instructions.Scope{Root: root}
	text, used, truncated, err := instructions.AssembleForScope(files, 0, &cfg.InstructionScope)
	require.NoError(t, err)
	require.False(t, truncated)
	for _, file := range used {
		cfg.InstructionFiles = append(cfg.InstructionFiles, file.Path)
	}
	cfg.HostPrompt = instructions.HostPrompt("custom", text, "")
	cfg.Sandbox.Workspace = ws
	settings := e.settings().WithMode(approval.ModeWorkspace)
	settings.Workspace, settings.SystemPrompt = ws, cfg.HostPrompt
	s, ev := preparedSession(t, cfg, settings, "")
	send(t, s, ev, "first")
	ruleFile(t, root, "guide.md", "changed shared policy")
	send(t, s, ev, "refresh")
	send(t, s, ev, "continue")

	req := e.llm.Requests()
	require.Len(t, req, 3)
	require.Len(t, req[0].DeveloperTexts, 1, "unchanged startup files need no correction")
	require.Len(t, req[1].DeveloperTexts, 2)
	update := req[1].DeveloperTexts[1]
	assert.Equal(t, 1, strings.Count(update, "changed shared policy"))
	assert.Equal(t, 1, strings.Count(update, "specific guidance"))
	assert.Equal(t, req[1].DeveloperTexts, req[2].DeveloperTexts)
}

func TestPatchRulesWorkspaceChain(t *testing.T) {
	t.Parallel()

	for _, kind := range []string{"direct", "include", "link"} {
		t.Run(kind, func(t *testing.T) {
			pause := make(chan struct{})
			attempt := applyPatch(apiPatch)[0]
			attempt.Gate = pause
			e := newEnv(t, fakellm.Reply{Text: "one"}, attempt, fakellm.Reply{Text: "stopped"})
			root := e.Workspace
			e.Workspace = filepath.Join(root, ".agents", "example")
			ruleFile(t, root, ".git/HEAD", "marker")
			ruleFile(t, root, ".agents/AGENTS.md", "trusted ancestor")
			ruleFile(t, e.Workspace, ".agents/AGENTS.md", "private descendant")
			file := "AGENTS.md"
			if kind != "direct" {
				file = "policy.md"
			}
			ruleFile(t, e.Workspace, file, "active workspace")
			switch kind {
			case "include":
				ruleFile(t, e.Workspace, "AGENTS.md", "@policy.md")
			case "link":
				require.NoError(t, os.Symlink(file, filepath.Join(e.Workspace, "AGENTS.md")))
			}
			cfg := preparedConfig(e)
			files, err := instructions.Discover(e.Workspace, nil, instructions.Options{})
			require.NoError(t, err)
			cfg.InstructionScope = instructions.Scope{Root: root}
			text, used, truncated, err := instructions.AssembleForScope(files, 0, &cfg.InstructionScope)
			require.NoError(t, err)
			require.False(t, truncated)
			require.Contains(t, text, "active workspace")
			for _, file := range used {
				cfg.InstructionFiles = append(cfg.InstructionFiles, file.Path)
			}
			cfg.HostPrompt = instructions.HostPrompt("custom", text, "")
			settings := e.settings().WithMode(approval.ModeWorkspace)
			settings.SystemPrompt = cfg.HostPrompt
			s, ev := preparedSession(t, cfg, settings, "")
			send(t, s, ev, "inspect .agents/private.go")
			ruleFile(t, e.Workspace, file, "refreshed workspace")
			_, err = s.Submit("add api/new.go")
			require.NoError(t, err)
			waitSeen(t, e.llm, 2)
			ruleFile(t, e.Workspace, file, "updated while pending")
			close(pause)
			ev.finished()
			req := e.llm.Requests()
			require.Len(t, req, 3)
			assert.Len(t, req[0].DeveloperTexts, 1, "unchanged startup files need no correction")
			update := strings.Join(req[1].DeveloperTexts, "\n")
			assert.Contains(t, update, "trusted ancestor")
			assert.Contains(t, update, "refreshed workspace")
			assert.NotContains(t, update, "private descendant")
			assert.Contains(t, strings.Join(req[2].ToolOutputs, "\n"), "updated while pending")
			assert.NoFileExists(t, filepath.Join(e.Workspace, "api/new.go"))
		})
	}
}

func TestPreparedUserFileInsideProject(t *testing.T) {
	t.Parallel()

	for _, project := range []bool{false, true} {
		name := "only user"
		if project {
			name = "user and project"
		}
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, fakellm.Reply{Text: "first"}, fakellm.Reply{Text: "same"}, fakellm.Reply{Text: "reopen"}, fakellm.Reply{Text: "again"})
			root := e.Workspace
			if project {
				ruleFile(t, root, "AGENTS.md", "workspace policy")
			}
			user := ruleFile(t, root, ".codex/AGENTS.md", "first user instruction")
			setup := func() embedded.Config {
				t.Helper()
				cfg := preparedConfig(e)
				files, err := instructions.Discover(root, []string{user}, instructions.Options{})
				require.NoError(t, err)
				cfg.InstructionScope = instructions.Scope{Root: root}.Bind(root)
				text, used, truncated, err := instructions.AssembleForScope(files, 0, &cfg.InstructionScope)
				require.NoError(t, err)
				require.False(t, truncated)
				for _, file := range used {
					cfg.InstructionFiles = append(cfg.InstructionFiles, file.Path)
				}
				cfg.HostPrompt = instructions.HostPrompt("custom", text, "")

				return cfg
			}
			cfg := setup()
			settings := e.settings().WithMode(approval.ModeWorkspace)
			settings.SystemPrompt = cfg.HostPrompt
			s, ev := preparedSession(t, cfg, settings, "")
			send(t, s, ev, "first")
			ruleFile(t, root, ".codex/AGENTS.md", "updated user instruction")
			send(t, s, ev, "unchanged until next setup")
			id := s.ID()
			require.NoError(t, s.Close())
			cfg = setup()
			settings.SystemPrompt = cfg.HostPrompt
			s, ev = preparedSession(t, cfg, settings, id)
			send(t, s, ev, "after setup")
			send(t, s, ev, "unchanged")

			req := e.llm.Requests()
			require.Len(t, req, 4)
			assert.Len(t, req[0].DeveloperTexts, 1, "no initial correction")
			assert.Equal(t, req[0].DeveloperTexts, req[1].DeveloperTexts)
			assert.Contains(t, req[1].System, "first user instruction")
			assert.Contains(t, req[2].System, "updated user instruction")
			assert.Len(t, req[2].DeveloperTexts, len(req[1].DeveloperTexts)+1, "new user fingerprint")
			assert.Equal(t, req[2].DeveloperTexts, req[3].DeveloperTexts)
			for _, r := range req {
				assert.NotContains(t, strings.Join(r.DeveloperTexts, "\n"), "user instruction")
			}
		})
	}
}
