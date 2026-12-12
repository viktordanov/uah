package embedded_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/instructions"
	"github.com/viktordanov/uah/testing/fakellm"
)

func TestPreparedContextSharedIncludes(t *testing.T) {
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
