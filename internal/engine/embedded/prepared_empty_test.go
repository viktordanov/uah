package embedded_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/contextprep"
	"github.com/viktordanov/uah/testing/fakellm"
)

// Leave preparation enabled with no applicable blocks outside a checkout.
func disabledModules(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, m := range contextprep.Builtins() {
		if m.Source == contextprep.SourceBuiltin {
			ruleFile(t, dir, filepath.Join(contextprep.ContextDir, m.Path+".md"), "---\nid: "+m.Meta.ID+"\ndescription: disabled for test\nenabled: false\n---\nunused")
		}
	}

	return dir
}

func TestPreparedContextEmptyReplay(t *testing.T) {
	t.Parallel()

	e := newEnv(t, fakellm.Reply{Text: "one"}, fakellm.Reply{Text: "two"}, fakellm.Reply{Text: "SUMMARY"}, fakellm.Reply{Text: "three"}, fakellm.Reply{Text: "four"})
	cfg := preparedConfig(e)
	cfg.ContextModules.UserDir = disabledModules(t)
	ruleFile(t, e.Workspace, "api/AGENTS.md", "API-specific rules")
	settings := e.settings().WithMode(approval.ModeWorkspace)
	s, ev := preparedSession(t, cfg, settings, "")
	send(t, s, ev, "read api/main.go")
	id := s.ID()
	require.NoError(t, s.Close())
	s, ev = preparedSession(t, cfg, settings, id)
	send(t, s, ev, "continue")
	require.NoError(t, s.Compact())
	send(t, s, ev, "after compaction")
	gitIn(t, e.Workspace, "init", "-q", "-b", "start")
	_, err := s.SetSettings(settings.WithMode(approval.ModeReadOnly))
	require.NoError(t, err)
	send(t, s, ev, "check the changes")

	req := e.llm.Requests()
	require.Len(t, req, 5)
	require.Len(t, req[0].DeveloperTexts, 1)
	assert.Contains(t, req[0].DeveloperTexts[0], "API-specific rules")
	for i, r := range req {
		assert.NotContains(t, strings.Join(r.DeveloperTexts, "\n"), contextprep.Empty, "request %d", i)
	}
	assert.Equal(t, req[0].DeveloperTexts, req[1].DeveloperTexts, "no repeat on resume")
	assert.Equal(t, req[0].DeveloperTexts, req[3].DeveloperTexts, "only the scope survives compaction")
	changes := strings.Join(req[4].DeveloperTexts, "\n")
	assert.Contains(t, changes, "Git branch: start")
	assert.Contains(t, changes, "Current permission mode: read-only")
}

func TestPreparedContextEmptyClear(t *testing.T) {
	t.Parallel()

	e := newEnv(t, fakellm.Reply{Text: "one"}, fakellm.Reply{Text: "two"}, fakellm.Reply{Text: "three"})
	cfg := preparedConfig(e)
	settings := e.settings().WithMode(approval.ModeWorkspace)
	ruleFile(t, e.Workspace, "api/AGENTS.md", "old scope")
	s, ev := preparedSession(t, cfg, settings, "")
	send(t, s, ev, "check api/main.go")
	id := s.ID()
	require.NoError(t, s.Close())
	cfg.ContextModules.UserDir = disabledModules(t)
	s, ev = preparedSession(t, cfg, settings, id)
	require.NoError(t, s.Clear())
	send(t, s, ev, "after clear")
	require.NoError(t, s.Close())
	s, ev = preparedSession(t, cfg, settings, id)
	send(t, s, ev, "continue")

	req := e.llm.Requests()
	require.Len(t, req, 3)
	require.Len(t, req[0].DeveloperTexts, 2)
	assert.Empty(t, req[1].DeveloperTexts)
	assert.Empty(t, req[2].DeveloperTexts)
}

func TestPreparedContextEmptyNoInstructions(t *testing.T) {
	t.Parallel()

	e := newEnv(t, fakellm.Reply{Text: "one"}, fakellm.Reply{Text: "two"})
	cfg := preparedConfig(e)
	cfg.ContextModules.UserDir = disabledModules(t)
	cfg.InstructionsOff = true
	ruleFile(t, e.Workspace, "api/AGENTS.md", "not active")
	s, ev := preparedSession(t, cfg, e.settings(), "")
	send(t, s, ev, "check api/main.go")
	send(t, s, ev, contextprep.Empty)
	req := e.llm.Requests()
	require.Len(t, req, 2)
	assert.Empty(t, req[0].DeveloperTexts)
	assert.Empty(t, req[1].DeveloperTexts)
	assert.Contains(t, req[1].UserTexts, contextprep.Empty, "only the developer marker is reserved")
}
