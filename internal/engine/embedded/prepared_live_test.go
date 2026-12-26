package embedded_test

import (
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/testing/fakellm"
)

// A mode change while the provider is answering must not cancel the
// answer or trigger a new one. The next tool result sees the change,
// and the next submit records just one durable correction.
func TestPreparedContextLiveMode(t *testing.T) {
	t.Parallel()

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

// Count the shell probe at the start of preparation. Subsequent tool
// results should reuse the rendered sandbox module, including its check.
func TestPreparedContextLiveModeReuse(t *testing.T) {
	t.Parallel()

	var gates [4]chan struct{}
	var release [4]func()
	var replies []fakellm.Reply
	for i := range gates {
		gates[i] = make(chan struct{})
		release[i] = sync.OnceFunc(func() { close(gates[i]) })
		defer release[i]()
		replies = append(replies, waitingTool(gates[i]))
	}
	e := newEnv(t, append(replies, fakellm.Reply{Text: "done"}, fakellm.Reply{Text: "continued"})...)
	cfg := preparedConfig(e)
	getenv := cfg.Getenv
	var probes atomic.Int32
	cfg.Getenv = func(key string) string {
		if key == "SHELL" {
			probes.Add(1)
		}
		return getenv(key)
	}
	cfg.ContextModules.UserDir = t.TempDir()
	module := func(body string) {
		ruleFile(t, cfg.ContextModules.UserDir, "context/sandbox/read-only.md", "---\nid: read-only\ndescription: permission test\nwhen: {sandbox: [read-only]}\ncheck: [/usr/bin/true]\n---\n"+body)
	}
	module("permission marker one")
	settings := e.settings().WithMode(approval.ModeWorkspace)
	s, ev := preparedSession(t, cfg, settings, "")
	_, err := s.Submit("do the work")
	require.NoError(t, err)
	waitSeen(t, e.llm, 1)
	apply := func(mode approval.Mode) {
		t.Helper()
		result, err := s.SetSettings(settings.WithMode(mode))
		require.NoError(t, err)
		require.Equal(t, session.AppliedLive, result)
	}
	apply(approval.ModeReadOnly)
	before := probes.Load()
	release[0]()
	waitSeen(t, e.llm, 2)
	first := probes.Load()
	require.Greater(t, first, before)
	module("permission marker two")
	release[1]()
	waitSeen(t, e.llm, 3)
	assert.Equal(t, first, probes.Load(), "no additional facts or checks for another result")
	apply(approval.ModeWorkspace)
	release[2]()
	waitSeen(t, e.llm, 4)
	apply(approval.ModeReadOnly)
	release[3]()
	ev.finished()
	ev.idle()
	assert.Greater(t, probes.Load(), first, "switching back needs a fresh correction")
	send(t, s, ev, "next task")
	req := e.llm.Requests()
	require.Len(t, req, 6)
	assert.Equal(t, req[1].DeveloperTexts, req[2].DeveloperTexts)
	assert.Equal(t, req[0].DeveloperTexts, req[3].DeveloperTexts)
	text := func(i int) string { return strings.Join(req[i].DeveloperTexts, "\n") }
	for _, i := range []int{1, 2, 4, 5} {
		assert.Equal(t, 1, strings.Count(text(i), "Current permission mode: read-only."))
	}
	if strings.Contains(text(1), "permission marker one") {
		assert.Contains(t, text(4), "permission marker two")
		assert.NotContains(t, text(4), "permission marker one")
	}
}

// A live clear can complete without opening another run. Its fresh
// baseline must also survive the next open of the same session.
func TestPreparedContextLiveClearAtEnd(t *testing.T) {
	t.Parallel()

	for _, enabled := range []bool{true, false} {
		t.Run(fmt.Sprint(enabled), func(t *testing.T) {
			gate := make(chan struct{})
			finish := sync.OnceFunc(func() { close(gate) })
			defer finish()
			e := newEnv(t, fakellm.Reply{Text: "final answer", Gate: gate}, fakellm.Reply{Text: "new answer"}, fakellm.Reply{Text: "again"})
			ruleFile(t, e.Workspace, "api/AGENTS.md", "obsolete API rules")
			cfg := preparedConfig(e)
			settings := e.settings().WithMode(approval.ModeWorkspace)
			s, ev := preparedSession(t, cfg, settings, "")
			_, err := s.Submit("old task api/a.go")
			require.NoError(t, err)
			waitSeen(t, e.llm, 1)
			require.NoError(t, s.Clear())
			finish()
			ev.finished()
			ev.idle()
			id := s.ID()
			require.NoError(t, s.Close())
			cfg.ContextPreparation = enabled
			for i, prompt := range []string{"new task", "follow up"} {
				s, ev = preparedSession(t, cfg, settings, id)
				send(t, s, ev, prompt)
				require.NoError(t, s.Close())
				req := e.llm.Requests()
				require.Len(t, req, i+2)
				assert.Contains(t, strings.Join(req[0].DeveloperTexts, "\n"), "obsolete API rules")
				assert.NotContains(t, strings.Join(req[i+1].DeveloperTexts, "\n"), "obsolete API rules")
				assert.Equal(t, []string{"new task", "follow up"}[:i+1], req[i+1].UserTexts)
			}
		})
	}
}

func TestPreparedContextLiveClear(t *testing.T) {
	t.Parallel()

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
	t.Parallel()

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
	t.Parallel()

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
	t.Parallel()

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

func TestPreparedContextEmptyScope(t *testing.T) {
	t.Parallel()

	e := newEnv(t, fakellm.Reply{Text: "one"}, fakellm.Reply{Text: "two"}, fakellm.Reply{Text: "three"})
	ruleFile(t, e.Workspace, "api/main.go", "package api")
	cfg, settings := preparedConfig(e), e.settings().WithMode(approval.ModeWorkspace)
	s, ev := preparedSession(t, cfg, settings, "")
	send(t, s, ev, "check api/main.go")
	id := s.ID()
	require.NoError(t, s.Close())
	ruleFile(t, e.Workspace, "api/AGENTS.md", "rules for new API")
	s, ev = preparedSession(t, cfg, settings, id)
	send(t, s, ev, "continue")
	send(t, s, ev, "again")
	req := e.llm.Requests()
	require.Len(t, req, 3)
	assert.Len(t, req[0].DeveloperTexts, 1)
	assert.Contains(t, strings.Join(req[1].DeveloperTexts, "\n"), "rules for new API")
	assert.Equal(t, req[1].DeveloperTexts, req[2].DeveloperTexts)
}

func TestPreparedContextDeepHistory(t *testing.T) {
	t.Parallel()

	e := newEnv(t, fakellm.Reply{Text: "one"}, fakellm.Reply{Text: "two"}, fakellm.Reply{Text: "three"}, fakellm.Reply{Text: "four"}, fakellm.Reply{Text: "five"})
	s, ev := preparedSession(t, preparedConfig(e), e.settings().WithMode(approval.ModeWorkspace), "")
	var paths []string
	for i := range 65 {
		dir := fmt.Sprintf("group%02d/api", i)
		ruleFile(t, e.Workspace, dir+"/AGENTS.md", "rules for "+dir)
		paths = append(paths, dir+"/file.go")
		if len(paths) == 32 || i == 64 {
			send(t, s, ev, strings.Join(paths, " "))
			paths = nil
		}
	}
	ruleFile(t, e.Workspace, "group00/api/AGENTS.md", "oldest changed")
	ruleFile(t, e.Workspace, "group64/api/AGENTS.md", "newest changed")
	send(t, s, ev, "continue")
	send(t, s, ev, "continue again")
	req := e.llm.Requests()
	require.Len(t, req, 5)
	text := strings.Join(req[3].DeveloperTexts, "\n")
	assert.True(t, strings.Contains(text, "oldest changed"))
	assert.True(t, strings.Contains(text, "newest changed"))
	assert.False(t, strings.Contains(text, "too many directories"))
	assert.True(t, slices.Equal(req[3].DeveloperTexts, req[4].DeveloperTexts))
}

func TestPreparedContextNoRuleChurn(t *testing.T) {
	t.Parallel()

	e := newEnv(t, fakellm.Reply{Text: "one"}, fakellm.Reply{Text: "two"}, fakellm.Reply{Text: "three"}, fakellm.Reply{Text: "four"})
	s, ev := preparedSession(t, preparedConfig(e), e.settings().WithMode(approval.ModeWorkspace), "")
	for _, name := range []string{"a", "b", "c"} {
		ruleFile(t, e.Workspace, name+"/AGENTS.md", strings.Repeat(name, 24000))
		send(t, s, ev, "inspect "+name+"/main.go")
	}
	send(t, s, ev, "continue")
	req := e.llm.Requests()
	require.Len(t, req, 4)
	assert.True(t, slices.Equal(req[2].DeveloperTexts, req[3].DeveloperTexts))
}
