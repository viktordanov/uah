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

// Match startup discovery, then change the link behind the fixed prompt.
// An unsafe target must not revoke the last rules or authorize a write.
func TestPreparedContextLinkedProjectRule(t *testing.T) {
	t.Parallel()

	e := newEnv(t, fakellm.Reply{Text: "first"}, fakellm.Reply{Text: "second"}, applyPatch(apiPatch)[0], fakellm.Reply{Text: "stop"}, fakellm.Reply{Text: "fixed"})
	link := filepath.Join(e.Workspace, "AGENTS.md")
	ruleFile(t, e.Workspace, "policy.md", "initial local policy")
	require.NoError(t, os.Symlink("policy.md", link))
	files, err := instructions.Discover(e.Workspace, nil, instructions.Options{RootMarkers: []string{}})
	require.NoError(t, err)
	host, loaded, _, err := instructions.Assemble(files, instructions.DefaultMaxBytes)
	require.NoError(t, err)
	require.Len(t, loaded, 1)
	cfg := preparedConfig(e)
	cfg.HostPrompt = instructions.HostPrompt("custom", host, "")
	cfg.InstructionFiles = []string{loaded[0].Path}
	settings := e.settings().WithMode(approval.ModeWorkspace)
	settings.SystemPrompt = cfg.HostPrompt
	s, ev := preparedSession(t, cfg, settings, "")
	send(t, s, ev, "hello")
	ruleFile(t, e.Workspace, "policy.md", "updated local policy")
	send(t, s, ev, "continue")
	id := s.ID()
	require.NoError(t, s.Close())

	outside := ruleFile(t, t.TempDir(), "external", "EXTERNAL RULE")
	require.NoError(t, os.Remove(link))
	require.NoError(t, os.Symlink(outside, link))
	s, ev = preparedSession(t, cfg, settings, id)
	send(t, s, ev, "add a file")
	assert.NoFileExists(t, filepath.Join(e.Workspace, "api/new.go"))
	require.NoError(t, os.Remove(link))
	require.NoError(t, os.Symlink("policy.md", link))
	send(t, s, ev, "continue")

	req := e.llm.Requests()
	require.Len(t, req, 5)
	assert.Contains(t, req[0].System, "initial local policy")
	assert.Len(t, req[0].DeveloperTexts, 1, "no correction to the unchanged linked file")
	assert.Contains(t, strings.Join(req[1].DeveloperTexts, "\n"), "updated local policy")
	assert.Contains(t, strings.Join(req[2].DeveloperTexts, "\n"), "Keep the last known rules")
	assert.Contains(t, strings.Join(req[3].ToolOutputs, "\n"), "could not check the instructions")
	latest := strings.Join(req[4].DeveloperTexts, "\n")
	assert.Contains(t, latest, "checked successfully")
	assert.Equal(t, 1, strings.Count(latest, "updated local policy"))
	assert.NotContains(t, latest, "No project instruction files")
	assert.NotContains(t, latest, "EXTERNAL RULE")
	assert.NotContains(t, strings.Join(req[4].ToolOutputs, "\n"), "EXTERNAL RULE")
}

func TestPatchRulesLinkChangedWhilePending(t *testing.T) {
	e := newEnv(t, applyPatch(apiPatch)...)
	ruleFile(t, e.Workspace, "api/policy.md", "visible policy")
	ruleFile(t, e.Workspace, "api/.git/policy.md", "private policy")
	link := filepath.Join(e.Workspace, "api/AGENTS.md")
	require.NoError(t, os.Symlink("policy.md", link))
	embedded.BeforePatchWrite(t, func() {
		assert.NoError(t, os.Remove(link))
		assert.NoError(t, os.Symlink(".git/policy.md", link))
	})
	s, ev := preparedSession(t, preparedConfig(e), e.settings().WithMode(approval.ModeWorkspace), "")
	send(t, s, ev, "add api/new.go")
	assert.NoFileExists(t, filepath.Join(e.Workspace, "api/new.go"))
	req := e.llm.Requests()
	require.Len(t, req, 2)
	assert.Contains(t, strings.Join(req[0].DeveloperTexts, "\n"), "visible policy")
	output := strings.Join(req[1].ToolOutputs, "\n")
	assert.Contains(t, output, "could not recheck the instructions")
	assert.NotContains(t, output, "private policy")
}

func TestPatchRulesLiveScopeParent(t *testing.T) {
	t.Parallel()

	gate := make(chan struct{})
	attempt := applyPatch("*** Add File: api/db/new.go\n+package db")[0]
	e := newEnv(t, attempt, fakellm.Reply{Text: "pause", Gate: gate}, fakellm.Reply{Text: "answer"}, fakellm.Reply{Text: "later"})
	ruleFile(t, e.Workspace, "api/db/AGENTS.md", "leaf policy")
	cfg, settings := preparedConfig(e), e.settings().WithMode(approval.ModeWorkspace)
	s, ev := preparedSession(t, cfg, settings, "")
	_, err := s.Submit("add a file")
	require.NoError(t, err)
	waitSeen(t, e.llm, 2)
	ruleFile(t, e.Workspace, "api/AGENTS.md", "new parent")
	_, err = s.SteerNow("continue")
	require.NoError(t, err)
	close(gate)
	ev.finished()
	ev.idle()
	id := s.ID()
	require.NoError(t, s.Close())
	s, ev = preparedSession(t, cfg, settings, id)
	send(t, s, ev, "continue after reopening")
	req := e.llm.Requests()
	require.Len(t, req, 4)
	assert.Contains(t, strings.Join(req[1].ToolOutputs, "\n"), "leaf policy")
	text := strings.Join(req[2].DeveloperTexts, "\n")
	assert.Contains(t, text, "new parent")
	assert.Contains(t, text, "leaf policy")
	assert.Equal(t, req[2].DeveloperTexts, req[3].DeveloperTexts)
}

func TestPatchRulesDirectoryRemovedBeforeAdd(t *testing.T) {
	t.Parallel()

	ready, retry := make(chan struct{}), make(chan struct{})
	first := applyPatch("*** Add File: api/db/new.go\n+package db")[0]
	second := first
	first.Gate, second.Gate = ready, retry
	e := newEnv(t, first, second, fakellm.Reply{Text: "done"})
	ruleFile(t, e.Workspace, "api/AGENTS.md", "parent policy")
	ruleFile(t, e.Workspace, "api/db/AGENTS.md", "leaf policy")
	s, ev := preparedSession(t, preparedConfig(e), e.settings().WithMode(approval.ModeWorkspace), "")
	_, err := s.Submit("add api/db/new.go")
	require.NoError(t, err)
	waitSeen(t, e.llm, 1)
	dir := filepath.Join(e.Workspace, "api")
	require.NoError(t, os.Rename(dir, dir+"-old"))
	close(ready)
	waitSeen(t, e.llm, 2)
	assert.NoDirExists(t, dir)
	req := e.llm.Requests()
	require.Len(t, req[1].ToolOutputs, 1)
	assert.Equal(t, 2, strings.Count(req[1].ToolOutputs[0], "no longer applies"))
	close(retry)
	ev.finished()
	assert.Equal(t, "package db\n", readFile(t, filepath.Join(dir, "db/new.go")))
}

func TestPatchRulesRetainedScopeParent(t *testing.T) {
	t.Parallel()

	for _, kind := range []string{"leaf", "gone", "disabled then enabled"} {
		t.Run(kind, func(t *testing.T) {
			attempt := applyPatch("*** Add File: api/db/new.go\n+package db")[0]
			e := newEnv(t, attempt, fakellm.Reply{Text: "stop"}, fakellm.Reply{Text: "wait"}, fakellm.Reply{Text: "again"}, fakellm.Reply{Text: "done"})
			ruleFile(t, e.Workspace, "api/db/AGENTS.md", "leaf rules")
			cfg, settings := preparedConfig(e), e.settings().WithMode(approval.ModeWorkspace)
			s, ev := preparedSession(t, cfg, settings, "")
			send(t, s, ev, "add a file")
			id := s.ID()
			require.NoError(t, s.Close())
			if kind == "gone" {
				require.NoError(t, os.Rename(filepath.Join(e.Workspace, "api/db"), filepath.Join(e.Workspace, "db-old")))
			}
			ruleFile(t, e.Workspace, "api/AGENTS.md", "parent policy discovered later")
			if kind == "disabled then enabled" {
				cfg.ContextPreparation = false
				s, ev = preparedSession(t, cfg, settings, id)
				send(t, s, ev, "wait")
				require.NoError(t, s.Close())
				assert.NotContains(t, strings.Join(e.llm.Requests()[2].DeveloperTexts, "\n"), "parent policy discovered later")
				cfg.ContextPreparation = true
			}
			s, ev = preparedSession(t, cfg, settings, id)
			send(t, s, ev, "continue in shell")
			send(t, s, ev, "continue again")
			req := e.llm.Requests()
			require.GreaterOrEqual(t, len(req), 4)
			assert.Contains(t, strings.Join(req[1].ToolOutputs, "\n"), "leaf rules")
			first, last := req[len(req)-2], req[len(req)-1]
			text := strings.Join(first.DeveloperTexts, "\n")
			assert.Equal(t, 1, strings.Count(text, "parent policy discovered later"))
			if kind == "gone" {
				assert.Contains(t, text, "no longer applies")
			} else {
				assert.Contains(t, text, "leaf rules")
			}
			assert.Equal(t, first.DeveloperTexts, last.DeveloperTexts)
		})
	}
}

// Even after both scopes leave Recent, their original messages are
// visible before compaction. Check the old spelling without following a link.
func TestPreparedContextMissingAfterEviction(t *testing.T) {
	t.Parallel()

	for _, change := range []string{"renamed", "regular file", "external link", "broken link"} {
		t.Run(change, func(t *testing.T) {
			e := newEnv(t)
			cfg, settings := preparedConfig(e), e.settings().WithMode(approval.ModeWorkspace)
			s, ev := preparedSession(t, cfg, settings, "")
			for _, dir := range []string{"a", "a/db", "b", "c"} {
				ruleFile(t, e.Workspace, dir+"/AGENTS.md", dir+" policy "+strings.Repeat("x", 31000))
				send(t, s, ev, "read "+dir+"/main.go")
			}
			id := s.ID()
			require.NoError(t, s.Close())
			old := filepath.Join(e.Workspace, "a")
			require.NoError(t, os.Rename(old, old+"-renamed"))
			linked := strings.Contains(change, "link")
			if linked {
				target := t.TempDir()
				if change == "external link" {
					ruleFile(t, target, "db/AGENTS.md", "MUST NOT READ")
				} else {
					target = filepath.Join(target, "absent")
				}
				require.NoError(t, os.Symlink(target, old))
			} else if change == "regular file" {
				require.NoError(t, os.WriteFile(old, []byte("no directory"), 0o600))
			}

			s, ev = preparedSession(t, cfg, settings, id)
			send(t, s, ev, "compare a/db/new.go and a/db/other.go and untouched/empty.go")
			const removed = "earlier instruction file in this directory no longer applies"
			if linked {
				req := e.llm.Requests()
				require.Len(t, req, 5)
				text := strings.Join(req[4].DeveloperTexts, "\n")
				assert.NotContains(t, text, "MUST NOT READ")
				assert.NotContains(t, text, removed)
				assert.True(t, strings.Contains(text, "cannot verify instruction link"), "unknown does not mean absent")
				require.NoError(t, os.Remove(old))
				send(t, s, ev, "continue after removing the link")
			}
			send(t, s, ev, "check a/db/new.go again")
			req := e.llm.Requests()
			for _, r := range req[len(req)-2:] {
				text := strings.Join(r.DeveloperTexts, "\n")
				assert.Equal(t, 2, strings.Count(text, removed), "revoke each missing ancestor once")
				assert.False(t, strings.Contains(text, "untouched"))
				assert.False(t, strings.Contains(text, "MUST NOT READ"))
			}
		})
	}
}

func TestPreparedContextDeletedAfterEviction(t *testing.T) {
	t.Parallel()

	e := newEnv(t, fakellm.Reply{Text: "a"}, fakellm.Reply{Text: "b"}, fakellm.Reply{Text: "c"}, fakellm.Reply{Text: "removed"}, fakellm.Reply{Text: "still absent"}, fakellm.Reply{Text: "cleared"})
	cfg, settings := preparedConfig(e), e.settings().WithMode(approval.ModeWorkspace)
	s, ev := preparedSession(t, cfg, settings, "")
	for _, dir := range []string{"a", "b", "c"} {
		ruleFile(t, e.Workspace, dir+"/AGENTS.md", dir+" policy "+strings.Repeat("x", 24000))
		send(t, s, ev, "read "+dir+"/main.go")
	}
	id := s.ID()
	require.NoError(t, s.Close())
	require.NoError(t, os.Remove(filepath.Join(e.Workspace, "a", "AGENTS.md")))
	s, ev = preparedSession(t, cfg, settings, id)
	send(t, s, ev, "compare a/main.go and no-rule/main.go")
	send(t, s, ev, "again a/main.go")
	require.NoError(t, s.Clear())
	send(t, s, ev, "start over in a/main.go")
	requests := e.llm.Requests()
	require.Len(t, requests, 6)
	before := strings.Join(requests[2].DeveloperTexts, "\n")
	require.Contains(t, before, "a policy")
	const removed = "earlier instruction file in this directory no longer applies"
	for _, i := range []int{3, 4} {
		text := strings.Join(requests[i].DeveloperTexts, "\n")
		require.Equal(t, 1, strings.Count(text, removed))
		assert.Greater(t, strings.LastIndex(text, removed), strings.Index(text, "a policy"))
		assert.NotContains(t, text, "no-rule")
	}
	assert.NotContains(t, strings.Join(requests[5].DeveloperTexts, "\n"), removed)
}
