package embedded_test

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/contextprep"
	"github.com/viktordanov/uah/internal/engine/embedded"
	"github.com/viktordanov/uah/internal/instructions"
	"github.com/viktordanov/uah/internal/sandbox"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/testing/fakellm"
)

func preparedConfig(e *env) embedded.Config {
	return embedded.Config{
		StateDir: e.StateDir, Provider: "openai", Getenv: e.getenv, ContextPreparation: true,
		Sandbox:    &sandbox.Policy{Mode: sandbox.WorkspaceWrite, Workspace: e.Workspace},
		SandboxDir: filepath.Join(e.StateDir, "sandbox"),
	}
}

func preparedSession(t *testing.T, cfg embedded.Config, settings session.Settings, id string) (*session.Session, *events) {
	t.Helper()
	s, err := session.Open(t.Context(), embedded.New(cfg), session.Options{ID: id, Resumed: id != "", Settings: settings})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })

	return s, &events{t: t, s: s}
}

func gitIn(t *testing.T, workspace string, args ...string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	out, err := exec.CommandContext(t.Context(), "git", append([]string{"-C", workspace}, args...)...).CombinedOutput()
	require.NoError(t, err, string(out))
}

func ruleFile(t *testing.T, workspace, name, text string) string {
	t.Helper()
	path := filepath.Join(workspace, name)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, []byte(text), 0o600))

	return path
}

func TestPreparedContextTransitions(t *testing.T) {
	t.Parallel()

	e := newEnv(t, fakellm.Reply{Text: "one"}, fakellm.Reply{Text: "two"}, fakellm.Reply{Text: "three"}, fakellm.Reply{Text: "four"}, fakellm.Reply{Text: "five"})
	gitIn(t, e.Workspace, "init", "-q", "-b", "start")
	cfg := preparedConfig(e)
	if _, err := cfg.Sandbox.Wrap([]string{"/bin/sh"}); err != nil {
		t.Skipf("no sandbox here: %v", err)
	}
	settings := e.settings().WithMode(approval.ModeWorkspace)
	s, ev := preparedSession(t, cfg, settings, "")
	send(t, s, ev, "first")
	gitIn(t, e.Workspace, "branch", "-m", "changed")
	settings = settings.WithMode(approval.ModeReadOnly)
	_, err := s.SetSettings(settings)
	require.NoError(t, err)
	send(t, s, ev, "second")
	id := s.ID()
	require.NoError(t, s.Close())
	s, ev = preparedSession(t, cfg, settings, id)
	send(t, s, ev, "reopened")
	require.NoError(t, s.Clear())
	send(t, s, ev, "after clear")
	send(t, s, ev, "unchanged")

	req := e.llm.Requests()
	require.Len(t, req, 5)
	require.Len(t, req[0].DeveloperTexts, 1)
	assert.Contains(t, req[0].DeveloperTexts[0], "Git branch: start")
	assert.Contains(t, req[0].DeveloperTexts[0], "Sandbox: workspace-write")
	require.Len(t, req[1].DeveloperTexts, 3)
	assert.Equal(t, req[0].Input, req[1].Input[:len(req[0].Input)], "cached prefix unchanged")
	assert.Equal(t, req[0].System, req[1].System)
	assert.Equal(t, req[1].DeveloperTexts, req[2].DeveloperTexts, "no change at resume")
	assert.Equal(t, req[3].DeveloperTexts, req[4].DeveloperTexts, "no change on ordinary submit")
	require.Len(t, req[3].DeveloperTexts, 1, "clear replaces the baseline")
	for _, i := range []int{1, 2, 3} {
		text := strings.Join(req[i].DeveloperTexts, "\n")
		assert.Greater(t, strings.LastIndex(text, "Git branch: changed"), strings.LastIndex(text, "Git branch: start"))
		assert.Greater(t, strings.LastIndex(text, "Sandbox: read-only"), strings.LastIndex(text, "Sandbox: workspace-write"))
		var definitions bytes.Buffer
		for _, definition := range req[i].ToolDefs {
			definitions.Write(definition)
		}
		assert.Contains(t, definitions.String(), "read-only")
	}
}

func TestPreparedContextRulesRewindAndCompact(t *testing.T) {
	t.Parallel()

	e := newEnv(t, fakellm.Reply{Text: "one"}, fakellm.Reply{Text: "two"}, fakellm.Reply{Text: "three"}, fakellm.Reply{Text: "rewound"}, fakellm.Reply{Text: "SUMMARY"}, fakellm.Reply{Text: "compacted"}, fakellm.Reply{Text: "reopened"}, fakellm.Reply{Text: "removed"})
	root := ruleFile(t, e.Workspace, "AGENTS.md", "root before")
	ruleFile(t, e.Workspace, "api/AGENTS.md", "nested one")
	ruleFile(t, e.Workspace, "docs/AGENTS.md", "unrelated")
	cfg := preparedConfig(e)
	settings := e.settings().WithMode(approval.ModeWorkspace)
	settings.SystemPrompt = instructions.HostPrompt("custom base", "## "+root+"\n\nroot before", "")
	cfg.HostPrompt = settings.SystemPrompt
	cfg.InstructionFiles = []string{root}
	s, ev := preparedSession(t, cfg, settings, "")
	send(t, s, ev, "inspect api/main.go")
	ruleFile(t, e.Workspace, "api/AGENTS.md", "nested two")
	second := send(t, s, ev, "continue")
	ruleFile(t, e.Workspace, "AGENTS.md", "root after")
	api := ruleFile(t, e.Workspace, "api/AGENTS.md", "nested three")
	send(t, s, ev, "check api/main.go")
	require.NoError(t, s.Rewind(second))
	send(t, s, ev, "after rewind")
	require.NoError(t, s.Compact())
	send(t, s, ev, "after compaction")
	id := s.ID()
	require.NoError(t, s.Close())
	s, ev = preparedSession(t, cfg, settings, id)
	send(t, s, ev, "after reopen")
	require.NoError(t, os.Remove(api))
	send(t, s, ev, "check api/main.go after removal")

	req := e.llm.Requests()
	require.Len(t, req, 8)
	for _, r := range req {
		assert.NotContains(t, strings.Join(r.DeveloperTexts, "\n"), "unrelated")
	}
	require.Len(t, req[0].DeveloperTexts, 2)
	assert.Contains(t, req[0].DeveloperTexts[1], "nested one")
	assert.Contains(t, strings.Join(req[1].DeveloperTexts, "\n"), "nested two")
	for _, i := range []int{2, 3, 5, 6} {
		text := strings.Join(req[i].DeveloperTexts, "\n")
		assert.Equal(t, 1, strings.Count(text, "nested three"), "request %d", i)
		assert.Equal(t, 1, strings.Count(text, "root after"), "request %d", i)
	}
	assert.NotContains(t, strings.Join(req[5].DeveloperTexts, "\n"), "nested two", "compaction keeps just the latest rule")
	assert.Equal(t, req[5].DeveloperTexts, req[6].DeveloperTexts)
	assert.Contains(t, strings.Join(req[7].DeveloperTexts, "\n"), "no longer applies")
}

func TestPreparedContextForkAndPaths(t *testing.T) {
	t.Parallel()

	e := newEnv(t, fakellm.Reply{Commands: []string{"echo parent"}}, fakellm.Reply{Text: "done"}, fakellm.Reply{Text: "child"}, fakellm.Reply{Text: "again"})
	gitIn(t, e.Workspace, "init", "-q", "-b", "parent")
	ruleFile(t, e.Workspace, "api/AGENTS.md", "API rules")
	ruleFile(t, e.Workspace, "api/sub/CLAUDE.md", "narrow rules")
	cfg := preparedConfig(e)
	cfg.InstructionScope = instructions.Scope{Root: e.Workspace, FallbackFilenames: []string{"CLAUDE.md"}}
	p, ev := preparedSession(t, cfg, e.settings().WithMode(approval.ModeWorkspace), "")
	send(t, p, ev, "read api/main.go")
	parent := e.llm.Requests()[1]
	require.NoError(t, embedded.New(cfg).Fork(t.Context(), p.ID(), "fork-1", parent.CallIDs[0]))
	gitIn(t, e.Workspace, "branch", "-m", "child")
	s, ev := preparedSession(t, cfg, e.settings().WithMode(approval.ModeReadOnly), "fork-1")
	send(t, s, ev, "read api/sub/main.go")
	send(t, s, ev, "read api/sub/main.go again")
	req := e.llm.Requests()
	require.Len(t, req, 4)
	texts := strings.Join(req[2].DeveloperTexts, "\n")
	for _, piece := range []string{"API rules", "narrow rules", "Git branch: child", "Current permission mode: read-only", "$TMPDIR (" + session.TempDir(filepath.Join(e.StateDir, "sessions"), "fork-1") + ")"} {
		assert.Equal(t, 1, strings.Count(texts, piece), piece)
	}
	assert.Equal(t, req[2].DeveloperTexts, req[3].DeveloperTexts)
}

func TestPreparedContextOptOutAndReplacementPrompt(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name                  string
		off, disabled, custom bool
	}{
		{name: "ordinary"}, {name: "instructions off", off: true}, {name: "preparation off", disabled: true}, {name: "replacement", custom: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t, fakellm.Reply{Text: "done"})
			ruleFile(t, e.Workspace, "api/AGENTS.md", "nested rule")
			cfg := preparedConfig(e)
			cfg.HostPrompt = "base"
			cfg.InstructionsOff = tc.off
			cfg.ContextPreparation = !tc.disabled
			settings := e.settings()
			settings.SystemPrompt = cfg.HostPrompt
			if tc.custom {
				settings.SystemPrompt = "replacement"
			}
			s, ev := preparedSession(t, cfg, settings, "")
			send(t, s, ev, "read api/main.go")
			req := e.llm.Requests()[0]
			text := strings.Join(req.DeveloperTexts, "\n")
			assert.Equal(t, !tc.disabled, strings.Contains(text, contextprep.Open))
			assert.Equal(t, !tc.off && !tc.disabled && !tc.custom, strings.Contains(text, "nested rule"))
			assert.NotContains(t, text, "none to search for")
			assert.NotContains(t, text, "no need to search")
		})
	}
}

func TestPreparedContextAliasAndBadSibling(t *testing.T) {
	t.Parallel()

	e := newEnv(t, fakellm.Reply{Text: "one"}, fakellm.Reply{Text: "two"}, fakellm.Reply{Text: "three"}, fakellm.Reply{Text: "four"})
	alias := filepath.Join(t.TempDir(), "alias")
	require.NoError(t, os.Symlink(e.Workspace, alias))
	cfg := preparedConfig(e)
	cfg.Sandbox.Workspace = alias
	settings := e.settings().WithMode(approval.ModeWorkspace)
	settings.Workspace = alias
	ruleFile(t, e.Workspace, "api/AGENTS.md", "API first")
	ruleFile(t, e.Workspace, "docs/AGENTS.md", "\xff")
	s, ev := preparedSession(t, cfg, settings, "")
	send(t, s, ev, "read docs/a.md and "+filepath.Join(alias, "api/a.go"))
	id := s.ID()
	require.NoError(t, s.Close())
	s, ev = preparedSession(t, cfg, settings, id)
	send(t, s, ev, "again")
	ruleFile(t, e.Workspace, "api/AGENTS.md", "API refreshed")
	send(t, s, ev, "continue")
	ruleFile(t, e.Workspace, "docs/AGENTS.md", "Docs repaired")
	send(t, s, ev, "again")
	req := e.llm.Requests()
	require.Len(t, req, 4)
	first := strings.Join(req[0].DeveloperTexts, "\n")
	assert.Contains(t, first, "API first")
	assert.Contains(t, first, "docs/AGENTS.md")
	assert.Contains(t, first, "instructions are not UTF-8")
	assert.Equal(t, req[0].DeveloperTexts, req[1].DeveloperTexts)
	assert.Contains(t, strings.Join(req[2].DeveloperTexts, "\n"), "API refreshed")
	last := strings.Join(req[3].DeveloperTexts, "\n")
	assert.Contains(t, last, "Docs repaired")
	assert.Contains(t, last, "no read errors")
	assert.Equal(t, 1, strings.Count(last, "instructions are not UTF-8"))
}

func TestPreparedContextUnreadableProjectSurvivesCompaction(t *testing.T) {
	t.Parallel()

	e := newEnv(t, fakellm.Reply{Text: "one"}, fakellm.Reply{Text: "two"}, fakellm.Reply{Text: "three"}, fakellm.Reply{Text: "SUMMARY"}, fakellm.Reply{Text: "after compact"}, fakellm.Reply{Text: "recovered"}, fakellm.Reply{Text: "stable"})
	root := ruleFile(t, e.Workspace, "AGENTS.md", "original root")
	cfg := preparedConfig(e)
	settings := e.settings().WithMode(approval.ModeWorkspace)
	settings.SystemPrompt = instructions.HostPrompt("custom base", "## "+root+"\n\noriginal root", "")
	cfg.HostPrompt = settings.SystemPrompt
	cfg.InstructionFiles = []string{root}
	s, ev := preparedSession(t, cfg, settings, "")
	send(t, s, ev, "start")
	ruleFile(t, e.Workspace, "AGENTS.md", "updated root")
	send(t, s, ev, "continue")
	ruleFile(t, e.Workspace, "AGENTS.md", "\xff")
	send(t, s, ev, "continue")
	require.NoError(t, s.Compact())
	send(t, s, ev, "continue after compact")
	ruleFile(t, e.Workspace, "AGENTS.md", "updated root")
	send(t, s, ev, "recovered")
	send(t, s, ev, "unchanged")
	req := e.llm.Requests()
	require.Len(t, req, 7)
	for _, i := range []int{2, 4, 5} {
		text := strings.Join(req[i].DeveloperTexts, "\n")
		assert.Contains(t, text, "updated root")
		assert.Equal(t, 1, strings.Count(text, "Could not refresh the workspace instructions"))
	}
	assert.Contains(t, strings.Join(req[5].DeveloperTexts, "\n"), "checked successfully")
	assert.Equal(t, req[5].DeveloperTexts, req[6].DeveloperTexts)
}

func TestPreparedTerminalRouteGroup(t *testing.T) {
	t.Parallel()

	e := newEnv(t, fakellm.Reply{Text: "first"}, fakellm.Reply{Text: "second"})
	ruleFile(t, e.Workspace, "app/(admin)/AGENTS.md", "apply admin instruction")
	ruleFile(t, e.Workspace, "app/(other)/AGENTS.md", "unrelated instruction")
	cfg := preparedConfig(e)
	settings := e.settings().WithMode(approval.ModeWorkspace)
	s, ev := preparedSession(t, cfg, settings, "")
	send(t, s, ev, "inspect app/(admin)")
	id := s.ID()
	require.NoError(t, s.Close())
	s, ev = preparedSession(t, cfg, settings, id)
	send(t, s, ev, "check [same route](app/(admin))")

	req := e.llm.Requests()
	require.Len(t, req, 2)
	for _, r := range req {
		prompt := strings.Join(r.DeveloperTexts, "\n")
		assert.Equal(t, 1, strings.Count(prompt, "apply admin instruction"))
		assert.NotContains(t, prompt, "unrelated instruction")
	}
}

func TestPreparedCheckoutBranchBytes(t *testing.T) {
	t.Parallel()

	ok := fakellm.Reply{Text: "ok"}
	e := newEnv(t, ok, ok, ok, ok)
	gitIn(t, e.Workspace, "init", "-q", "-b", "start")
	ruleFile(t, e.Workspace, "fixtures/http:/example/AGENTS.md", "local fixture rule")
	s, ev := preparedSession(t, preparedConfig(e), e.settings().WithMode(approval.ModeWorkspace), "")
	send(t, s, ev, "first")
	for _, name := range []string{"bytes-\xff", "bytes-\xfe"} {
		// An unborn branch needs only the symbolic ref in HEAD.
		gitIn(t, e.Workspace, "symbolic-ref", "HEAD", "refs/heads/"+name)
		require.Equal(t, name, contextprep.CurrentCheckout(t.Context(), e.Workspace).Branch)
		send(t, s, ev, "inspect 'fixtures/http://example/file.json'")
	}
	send(t, s, ev, "unchanged")
	req := e.llm.Requests()
	require.Equal(t, 4, len(req))
	first := strings.Join(req[1].DeveloperTexts, "\n")
	second := strings.Join(req[2].DeveloperTexts, "\n")
	assert.Contains(t, first, "bytes-\\xff")
	assert.NotContains(t, first, "bytes-\\xfe")
	assert.Contains(t, second, "bytes-\\xfe")
	assert.Equal(t, 1, strings.Count(second, "local fixture rule"))
	assert.Equal(t, req[2].DeveloperTexts, req[3].DeveloperTexts)
}
