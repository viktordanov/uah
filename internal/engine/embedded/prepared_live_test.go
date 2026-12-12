package embedded_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/testing/fakellm"
)

// A mode change while the provider is answering must not cancel the
// answer or trigger a new one. The next tool result sees the change,
// and the next submit records just one durable correction.
func TestPreparedContextLiveMode(t *testing.T) {
	gate := make(chan struct{})
	e := newEnv(t, fakellm.Reply{Commands: []string{"echo live"}, Gate: gate}, fakellm.Reply{Text: "done"}, fakellm.Reply{Text: "again"})
	cfg := preparedConfig(e)
	if _, err := cfg.Sandbox.Wrap([]string{"/bin/sh"}); err != nil {
		t.Skipf("no sandbox here: %v", err)
	}
	settings := e.settings().WithMode(approval.ModeWorkspace)
	s, ev := preparedSession(t, cfg, settings, "")
	_, err := s.Submit("check")
	require.NoError(t, err)
	waitSeen(t, e.llm, 1)
	_, err = s.SetSettings(settings.WithMode(approval.ModeReadOnly))
	require.NoError(t, err)
	close(gate)
	ev.finished()
	ev.idle()
	send(t, s, ev, "again")
	req := e.llm.Requests()
	require.Len(t, req, 3)
	require.Len(t, req[1].ToolOutputs, 1, "the pending response was kept")
	for _, r := range req[1:] {
		assert.Equal(t, 1, strings.Count(strings.Join(r.DeveloperTexts, "\n"), "Sandbox: read-only"))
	}
}

// A live clear can complete without opening another run. Its fresh
// baseline must also survive the next open of the same session.
func TestPreparedContextLiveClear(t *testing.T) {
	gate := make(chan struct{})
	e := newEnv(t, fakellm.Reply{Commands: []string{"echo live"}, Gate: gate}, fakellm.Reply{Text: "done"}, fakellm.Reply{Text: "again"})
	gitIn(t, e.Workspace, "init", "-q", "-b", "before")
	ruleFile(t, e.Workspace, "api/AGENTS.md", "rule before clear")
	cfg := preparedConfig(e)
	settings := e.settings().WithMode(approval.ModeWorkspace)
	s, ev := preparedSession(t, cfg, settings, "")
	_, err := s.Submit("check api/a.go")
	require.NoError(t, err)
	waitSeen(t, e.llm, 1)
	gitIn(t, e.Workspace, "branch", "-m", "fresh")
	require.NoError(t, s.Clear())
	close(gate)
	ev.finished()
	ev.idle()
	id := s.ID()
	require.NoError(t, s.Close())
	s, ev = preparedSession(t, cfg, settings, id)
	send(t, s, ev, "again")
	req := e.llm.Requests()
	require.Len(t, req, 3)
	assert.Contains(t, strings.Join(req[0].DeveloperTexts, "\n"), "rule before clear")
	for _, r := range req[1:] {
		require.Len(t, r.DeveloperTexts, 1)
		assert.Contains(t, r.DeveloperTexts[0], "Git branch: fresh")
		assert.NotContains(t, r.DeveloperTexts[0], "rule before clear")
	}
}

func TestPreparedContextFullHistoryNewPath(t *testing.T) {
	e := newEnv(t, fakellm.Reply{Text: "one"}, fakellm.Reply{Text: "two"}, fakellm.Reply{Text: "three"}, fakellm.Reply{Text: "four"}, fakellm.Reply{Text: "five"})
	s, ev := preparedSession(t, preparedConfig(e), e.settings().WithMode(approval.ModeWorkspace), "")
	for group := range 4 {
		var paths []string
		for i := range 32 {
			name := fmt.Sprintf("scope%03d", group*32+i)
			ruleFile(t, e.Workspace, name+"/AGENTS.md", "rules for "+name)
			paths = append(paths, name+"/main.go")
		}
		send(t, s, ev, strings.Join(paths, " "))
	}
	ruleFile(t, e.Workspace, "new/AGENTS.md", "fresh target rules")
	send(t, s, ev, "inspect new/a.go")
	req := e.llm.Requests()
	require.Len(t, req, 5)
	text := strings.Join(req[4].DeveloperTexts, "\n")
	assert.Contains(t, text, "fresh target rules")
	assert.NotContains(t, text, "too many directories")
}

func TestPreparedContextNewAncestor(t *testing.T) {
	e := newEnv(t, fakellm.Reply{Text: "one"}, fakellm.Reply{Text: "two"}, fakellm.Reply{Text: "three"})
	ruleFile(t, e.Workspace, "api/db/AGENTS.md", "existing leaf")
	s, ev := preparedSession(t, preparedConfig(e), e.settings().WithMode(approval.ModeWorkspace), "")
	send(t, s, ev, "check api/db/main.go")
	ruleFile(t, e.Workspace, "api/AGENTS.md", "new parent")
	send(t, s, ev, "continue")
	send(t, s, ev, "continue again")
	req := e.llm.Requests()
	require.Len(t, req, 3)
	assert.Contains(t, strings.Join(req[1].DeveloperTexts, "\n"), "new parent")
	assert.Equal(t, req[1].DeveloperTexts, req[2].DeveloperTexts)
}

func TestPreparedContextKeepFullRules(t *testing.T) {
	e := newEnv(t, fakellm.Reply{Text: "one"}, fakellm.Reply{Text: "two"}, fakellm.Reply{Text: "three"}, fakellm.Reply{Text: "four"})
	ruleFile(t, e.Workspace, "aaa/AGENTS.md", "abcdefghij")
	ruleFile(t, e.Workspace, "bbb/AGENTS.md", "other rule")
	cfg := preparedConfig(e)
	cfg.InstructionScope.MaxBytes = 10
	s, ev := preparedSession(t, cfg, e.settings().WithMode(approval.ModeWorkspace), "")
	send(t, s, ev, "check aaa/a.go and bbb/b.go")
	send(t, s, ev, "check bbb/b.go")
	send(t, s, ev, "continue")
	send(t, s, ev, "check aaa/a.go and bbb/b.go")
	req := e.llm.Requests()
	require.Len(t, req, 4)
	assert.Contains(t, strings.Join(req[1].DeveloperTexts, "\n"), "other rule")
	assert.Equal(t, req[1].DeveloperTexts, req[2].DeveloperTexts)
	assert.Equal(t, req[1].DeveloperTexts, req[3].DeveloperTexts)
}
