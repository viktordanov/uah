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
	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/engine/embedded"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/testing/fakellm"
)

const apiPatch = "*** Add File: api/new.go\n+package api"

func TestPatchRulesAlreadyInPrompt(t *testing.T) {
	t.Parallel()

	e := newEnv(t, applyPatch(apiPatch)...)
	ruleFile(t, e.Workspace, "api/AGENTS.md", "Use package api")
	s, ev := preparedSession(t, preparedConfig(e), e.settings().WithMode(approval.ModeWorkspace), "")
	send(t, s, ev, "add api/new.go")
	req := e.llm.Requests()
	require.Len(t, req, 2)
	assert.Contains(t, strings.Join(req[0].DeveloperTexts, "\n"), "Use package api")
	assert.Equal(t, "package api\n", readFile(t, filepath.Join(e.Workspace, "api/new.go")))
}

// A new target pauses before writing. A changed rule requires another
// explicit call. Nothing applies until the model has seen the latest text.
func TestPatchRulesRequireFreshRequest(t *testing.T) {
	t.Parallel()

	pause, next := make(chan struct{}), make(chan struct{})
	attempt := applyPatch(apiPatch)[0]
	second, third := attempt, attempt
	second.Gate = pause
	third.Gate = next
	e := newEnv(t, attempt, second, third, fakellm.Reply{Text: "done"})
	ruleFile(t, e.Workspace, "api/AGENTS.md", "initial policy")
	target := filepath.Join(e.Workspace, "api/new.go")
	s, ev := preparedSession(t, preparedConfig(e), e.settings().WithMode(approval.ModeWorkspace), "")
	_, err := s.Submit("add a file")
	require.NoError(t, err)
	waitSeen(t, e.llm, 2)
	assert.NoFileExists(t, target)
	assert.Contains(t, strings.Join(e.llm.Requests()[1].ToolOutputs, "\n"), "initial policy")
	ruleFile(t, e.Workspace, "api/AGENTS.md", "changed policy")
	close(pause)
	waitSeen(t, e.llm, 3)
	assert.NoFileExists(t, target)
	assert.Contains(t, strings.Join(e.llm.Requests()[2].ToolOutputs, "\n"), "changed policy")
	close(next)
	ev.finished()
	req := e.llm.Requests()
	require.Len(t, req, 4)
	require.Len(t, req[3].ToolOutputs, 3)
	assert.NotContains(t, req[3].ToolOutputs[2], "paused")
	assert.Equal(t, "package api\n", readFile(t, target))
}

func TestPatchRulesMoveRequiresBothScopes(t *testing.T) {
	t.Parallel()

	attempt := applyPatch("*** Update File: api/a.txt\n*** Move to: docs/a.txt\n@@\n-old\n+new")[0]
	e := newEnv(t, attempt, fakellm.Reply{Text: "stopped"})
	ruleFile(t, e.Workspace, "api/AGENTS.md", "source instruction")
	ruleFile(t, e.Workspace, "docs/AGENTS.md", "destination instruction")
	file := ruleFile(t, e.Workspace, "api/a.txt", "old\n")
	s, ev := preparedSession(t, preparedConfig(e), e.settings().WithMode(approval.ModeWorkspace), "")
	send(t, s, ev, "move a file")
	outputs := e.llm.Requests()[1].ToolOutputs
	require.Len(t, outputs, 1)
	assert.Contains(t, outputs[0], "source instruction")
	assert.Contains(t, outputs[0], "destination instruction")
	assert.Equal(t, "old\n", readFile(t, file))
	assert.NoFileExists(t, filepath.Join(e.Workspace, "docs/a.txt"))
}

func TestPatchRulesParallelCallsCannotApproveOneAnother(t *testing.T) {
	t.Parallel()

	first, second := applyPatch(apiPatch)[0], applyPatch("*** Add File: api/b.go\n+package api")[0]
	first.Calls = append(first.Calls, second.Calls...)
	e := newEnv(t, first, fakellm.Reply{Text: "stop"})
	ruleFile(t, e.Workspace, "api/AGENTS.md", "rules for both targets")
	s, ev := preparedSession(t, preparedConfig(e), e.settings().WithMode(approval.ModeWorkspace), "")
	send(t, s, ev, "add files")
	req := e.llm.Requests()
	require.Len(t, req, 2)
	require.Len(t, req[1].ToolOutputs, 2)
	for _, output := range req[1].ToolOutputs {
		assert.Contains(t, output, "rules for both targets")
	}
	assert.NoFileExists(t, filepath.Join(e.Workspace, "api/new.go"))
	assert.NoFileExists(t, filepath.Join(e.Workspace, "api/b.go"))
}

func TestPatchRulesChangedAfterApproval(t *testing.T) {
	e := newEnv(t, applyPatch(apiPatch)...)
	path := ruleFile(t, e.Workspace, "api/AGENTS.md", "original policy")
	var once sync.Once
	embedded.BeforePatchWrite(t, func() {
		once.Do(func() {
			assert.NoError(t, os.WriteFile(path, []byte("updated while pending"), 0o600))
		})
	})
	s, ev := preparedSession(t, preparedConfig(e), e.settings().WithMode(approval.ModeWorkspace), "")
	send(t, s, ev, "create api/new.go")
	assert.NoFileExists(t, filepath.Join(e.Workspace, "api/new.go"))
	assert.Contains(t, strings.Join(e.llm.Requests()[1].ToolOutputs, "\n"), "Instructions changed")
}

func TestPatchRulesDoNotReadOutsideWorkspace(t *testing.T) {
	t.Parallel()

	e := newEnv(t, applyPatch(apiPatch)...)
	outside := t.TempDir()
	ruleFile(t, outside, "AGENTS.md", "outside policy")
	require.NoError(t, os.Symlink(outside, filepath.Join(e.Workspace, "api")))
	s, ev := preparedSession(t, preparedConfig(e), e.settings().WithMode(approval.ModeReadOnly), "")
	send(t, s, ev, "create api/new.go")
	req := e.llm.Requests()
	require.Len(t, req, 2)
	assert.NotContains(t, strings.Join(req[0].DeveloperTexts, "\n"), "outside policy")
	assert.NotContains(t, strings.Join(req[1].ToolOutputs, "\n"), "outside policy")
	assert.Contains(t, strings.Join(req[1].ToolOutputs, "\n"), "approval")
	assert.NoFileExists(t, filepath.Join(outside, "new.go"))
}

func TestPatchRulesChangedAfterLimit(t *testing.T) {
	e := newEnv(t, applyPatch(apiPatch)...)
	path := ruleFile(t, e.Workspace, "api/AGENTS.md", "prefix old")
	cfg := preparedConfig(e)
	cfg.InstructionScope.MaxBytes = 6
	embedded.BeforePatchWrite(t, func() {
		assert.NoError(t, os.WriteFile(path, []byte("prefix new"), 0o600))
	})
	s, ev := preparedSession(t, cfg, e.settings().WithMode(approval.ModeWorkspace), "")
	send(t, s, ev, "create api/new.go")
	assert.NoFileExists(t, filepath.Join(e.Workspace, "api/new.go"))
	req := e.llm.Requests()
	require.Len(t, req, 2)
	assert.Contains(t, strings.Join(req[0].DeveloperTexts, "\n"), "Truncated")
	assert.Contains(t, strings.Join(req[1].ToolOutputs, "\n"), "Instructions changed")
}

func TestPatchRulesWorkspaceAlias(t *testing.T) {
	for _, when := range []string{"unchanged", "retargeted", "missing", "moved", "approved"} {
		t.Run(when, func(t *testing.T) {
			gate := make(chan struct{})
			release := sync.OnceFunc(func() { close(gate) })
			defer release()
			replies := applyPatch(apiPatch)
			replies[0].Gate = gate
			e := newEnv(t, replies...)
			alias := filepath.Join(t.TempDir(), "alias")
			require.NoError(t, os.Symlink(e.Workspace, alias))
			replacement := t.TempDir()
			ruleFile(t, e.Workspace, "api/AGENTS.md", "original policy")
			ruleFile(t, replacement, "api/AGENTS.md", "replacement policy")
			cfg := preparedConfig(e)
			settings := e.settings().WithMode(approval.ModeYolo)
			settings.Workspace, cfg.Sandbox.Workspace = alias, alias
			s, err := session.Open(t.Context(), embedded.New(cfg), session.Options{Settings: settings, Yolo: true})
			require.NoError(t, err)
			t.Cleanup(func() { _ = s.Close() })
			ev := &events{t: t, s: s}
			_, err = s.Submit("create api/new.go")
			require.NoError(t, err)
			waitSeen(t, e.llm, 1)
			retarget := func() {
				assert.NoError(t, os.Remove(alias))
				assert.NoError(t, os.Symlink(replacement, alias))
			}
			switch when {
			case "retargeted":
				retarget()
			case "missing":
				require.NoError(t, os.Remove(alias))
			case "moved":
				// The link still reaches the original directory, but its
				// canonical path would now point into a different checkout.
				moved := filepath.Join(filepath.Dir(e.Workspace), "moved")
				require.NoError(t, os.Rename(e.Workspace, moved))
				ruleFile(t, e.Workspace, "api/AGENTS.md", "replacement policy")
				require.NoError(t, os.Remove(alias))
				require.NoError(t, os.Symlink(moved, alias))
			case "approved":
				embedded.BeforePatchWrite(t, retarget)
			}
			release()
			ev.finished()
			req := e.llm.Requests()
			require.Len(t, req, 2)
			require.Len(t, req[1].ToolOutputs, 1)
			output := req[1].ToolOutputs[0]
			assert.NotContains(t, output, "replacement policy")
			assert.NoFileExists(t, filepath.Join(replacement, "api/new.go"))
			target := filepath.Join(e.Workspace, "api/new.go")
			if when == "retargeted" || when == "missing" || when == "moved" {
				assert.Contains(t, output, "workspace changed since setup")
				assert.NoFileExists(t, target)
				assert.NoFileExists(t, filepath.Join(alias, "api/new.go"))
				return
			}
			assert.Equal(t, "package api\n", readFile(t, target))
			if when == "approved" {
				got, err := os.Readlink(alias)
				require.NoError(t, err)
				assert.Equal(t, replacement, got)
			}
		})
	}
}

func TestPatchRulesCanonicalWorkspace(t *testing.T) {
	t.Parallel()

	e := newEnv(t, applyPatch(apiPatch)...)
	path := ruleFile(t, e.Workspace, "api/AGENTS.md", "stop before adding")
	alias := filepath.Join(filepath.Dir(e.Workspace), strings.ToUpper(filepath.Base(e.Workspace)))
	if _, err := os.Stat(alias); err != nil || alias == e.Workspace {
		t.Skip("case-sensitive workspace")
	}
	cfg := preparedConfig(e)
	settings := e.settings().WithMode(approval.ModeWorkspace)
	settings.Workspace = alias
	cfg.Sandbox.Workspace = alias
	s, ev := preparedSession(t, cfg, settings, "")
	send(t, s, ev, "add a file")
	req := e.llm.Requests()
	require.Len(t, req, 2)
	assert.Contains(t, strings.Join(req[1].ToolOutputs, "\n"), "stop before adding")
	assert.NoFileExists(t, filepath.Join(filepath.Dir(path), "new.go"))
}

func TestPatchRulesKeepFullRules(t *testing.T) {
	t.Parallel()

	change := "*** Add File: aaa/new.go\n+package aaa\n*** Add File: bbb/new.go\n+package bbb"
	e := newEnv(t, append([]fakellm.Reply{{Text: "one"}, {Text: "two"}}, applyPatch(change)...)...)
	ruleFile(t, e.Workspace, "aaa/AGENTS.md", "abcdefghij")
	ruleFile(t, e.Workspace, "bbb/AGENTS.md", "other rule")
	cfg := preparedConfig(e)
	cfg.InstructionScope.MaxBytes = 10
	s, ev := preparedSession(t, cfg, e.settings().WithMode(approval.ModeWorkspace), "")
	send(t, s, ev, "check aaa/a.go")
	send(t, s, ev, "check bbb/b.go")
	send(t, s, ev, "add both")
	assert.FileExists(t, filepath.Join(e.Workspace, "aaa/new.go"))
	assert.FileExists(t, filepath.Join(e.Workspace, "bbb/new.go"))
}

// The tool's output limit counts Unicode code points. Byte-sized frames
// must still decode both updates and authorize only a subsequent attempt.
func TestPatchRulesMultilingualNotices(t *testing.T) {
	t.Parallel()

	gate := make(chan struct{})
	attempt := applyPatch(apiPatch)[0]
	first := attempt
	first.Gate = gate
	e := newEnv(t, first, attempt, fakellm.Reply{Text: "done"})
	ruleFile(t, e.Workspace, "api/AGENTS.md", strings.Repeat("界", 8400)+" nested tail")
	target := filepath.Join(e.Workspace, "api/new.go")
	s, ev := preparedSession(t, preparedConfig(e), e.settings().WithMode(approval.ModeWorkspace), "")
	_, err := s.Submit("add a file")
	require.NoError(t, err)
	waitSeen(t, e.llm, 1)
	ruleFile(t, e.Workspace, "AGENTS.md", strings.Repeat("語", 8400)+" workspace tail")
	close(gate)
	ev.finished()
	req := e.llm.Requests()
	require.Len(t, req, 3)
	outputs := req[2].ToolOutputs
	require.Len(t, outputs, 2)
	require.Greater(t, len(outputs[0]), 40_000)
	assert.True(t, strings.Contains(outputs[0], "workspace tail\n</context_update>"))
	assert.True(t, strings.HasSuffix(outputs[0], "nested tail\n</context_update>"))
	assert.False(t, strings.Contains(outputs[1], "paused"))
	assert.FileExists(t, target)
}

func TestPatchRulesLargeNotices(t *testing.T) {
	t.Parallel()

	gate, last := make(chan struct{}), make(chan struct{})
	attempt := applyPatch(apiPatch)[0]
	first, third := attempt, attempt
	first.Gate, third.Gate = gate, last
	e := newEnv(t, first, attempt, third, fakellm.Reply{Text: "done"})
	ruleFile(t, e.Workspace, "api/AGENTS.md", strings.Repeat("x", 25000)+" nested tail")
	target := filepath.Join(e.Workspace, "api/new.go")
	s, ev := preparedSession(t, preparedConfig(e), e.settings().WithMode(approval.ModeWorkspace), "")
	_, err := s.Submit("add a file")
	require.NoError(t, err)
	waitSeen(t, e.llm, 1)
	ruleFile(t, e.Workspace, "AGENTS.md", strings.Repeat("y", 25000)+" workspace tail")
	close(gate)
	waitSeen(t, e.llm, 3)
	assert.NoFileExists(t, target)
	close(last)
	ev.finished()
	req := e.llm.Requests()
	require.Len(t, req, 4)
	outputs := req[3].ToolOutputs
	require.Len(t, outputs, 3)
	assert.True(t, strings.HasSuffix(outputs[0], "workspace tail\n</context_update>"))
	assert.True(t, strings.HasSuffix(outputs[1], "nested tail\n</context_update>"))
	assert.False(t, strings.Contains(outputs[2], "paused"))
	assert.FileExists(t, target)
}

func TestPatchRulesReopenAfterNotice(t *testing.T) {
	t.Parallel()

	for _, test := range []string{"same", "deleted", "changed"} {
		t.Run(test, func(t *testing.T) {
			attempt := applyPatch(apiPatch)[0]
			e := newEnv(t, attempt, fakellm.Reply{Text: "paused"}, attempt, fakellm.Reply{Text: "done"})
			path := ruleFile(t, e.Workspace, "api/AGENTS.md", "review these rules")
			target := filepath.Join(e.Workspace, "api/new.go")
			cfg, settings := preparedConfig(e), e.settings().WithMode(approval.ModeWorkspace)
			s, ev := preparedSession(t, cfg, settings, "")
			send(t, s, ev, "add a file")
			assert.NoFileExists(t, target)
			id := s.ID()
			require.NoError(t, s.Close())
			switch test {
			case "deleted":
				require.NoError(t, os.Remove(path))
			case "changed":
				ruleFile(t, e.Workspace, "api/AGENTS.md", "new revision")
			}
			s, ev = preparedSession(t, cfg, settings, id)
			send(t, s, ev, "continue")
			req := e.llm.Requests()
			require.Len(t, req, 4)
			require.Len(t, req[3].ToolOutputs, 2)
			require.Len(t, req[2].ToolOutputs, 1)
			assert.Contains(t, req[2].ToolOutputs[0], "review these rules")
			assert.Contains(t, req[2].ToolOutputs[0], "new patch.\n\n<context_update")
			last := req[3].ToolOutputs[1]
			assert.NotContains(t, last, "paused")
			assert.FileExists(t, target)
			// The resumed submit supplied any changes before the retry.
			before := strings.Join(req[2].DeveloperTexts, "\n")
			switch test {
			case "deleted":
				assert.Contains(t, before, "no longer applies")
			case "changed":
				assert.Contains(t, before, "new revision")
			case "same":
				assert.Contains(t, before, "review these rules")
			}
		})
	}
}

func TestPatchRulesProtectedDescendant(t *testing.T) {
	t.Parallel()

	e := newEnv(t, applyPatch("*** Add File: api/.claude/settings.json\n+{}")...)
	ruleFile(t, e.Workspace, "api/AGENTS.md", "check eligible parent")
	ruleFile(t, e.Workspace, "api/.claude/AGENTS.md", "ignore protected child")
	s, ev := preparedSession(t, preparedConfig(e), e.settings().WithMode(approval.ModeWorkspace), "")
	send(t, s, ev, "add a file")
	got := e.llm.Requests()[1].ToolOutputs[0]
	assert.Contains(t, got, "check eligible parent")
	assert.NotContains(t, got, "ignore protected child")
	assert.NoFileExists(t, filepath.Join(e.Workspace, "api/.claude/settings.json"))
}

func TestPatchRulesUncheckableName(t *testing.T) {
	t.Parallel()

	e := newEnv(t, applyPatch("*** Add File: api/tab\tfile.go\n+package api")...)
	ruleFile(t, e.Workspace, "api/AGENTS.md", "eligible")
	s, ev := preparedSession(t, preparedConfig(e), e.settings().WithMode(approval.ModeWorkspace), "")
	send(t, s, ev, "add a file")
	assert.Contains(t, e.llm.Requests()[1].ToolOutputs[0], "could not check the instructions")
	assert.NoFileExists(t, filepath.Join(e.Workspace, "api/tab\tfile.go"))
}

func TestPatchRulesRestoreBeforeShell(t *testing.T) {
	t.Parallel()

	gate := make(chan struct{})
	attempt := applyPatch(apiPatch)[0]
	attempt.Gate = gate
	e := newEnv(t, attempt, fakellm.Reply{Text: "stop"}, fakellm.Reply{Text: "continue"}, fakellm.Reply{Text: "done"})
	ruleFile(t, e.Workspace, "api/AGENTS.md", "original policy A")
	cfg, settings := preparedConfig(e), e.settings().WithMode(approval.ModeWorkspace)
	s, ev := preparedSession(t, cfg, settings, "")
	_, err := s.Submit("add api/new.go")
	require.NoError(t, err)
	waitSeen(t, e.llm, 1)
	ruleFile(t, e.Workspace, "api/AGENTS.md", "policy B")
	close(gate)
	ev.finished()
	assert.Contains(t, e.llm.Requests()[1].ToolOutputs[0], "policy B")
	id := s.ID()
	require.NoError(t, s.Close())
	ruleFile(t, e.Workspace, "api/AGENTS.md", "original policy A")
	s, ev = preparedSession(t, cfg, settings, id)
	send(t, s, ev, "continue in shell")
	send(t, s, ev, "continue again")
	req := e.llm.Requests()
	require.Len(t, req, 4)
	assert.Equal(t, 2, strings.Count(strings.Join(req[2].DeveloperTexts, "\n"), "original policy A"))
	assert.Equal(t, req[2].DeveloperTexts, req[3].DeveloperTexts)
}

func TestPreparedContextInvalidCandidate(t *testing.T) {
	t.Parallel()

	e := newEnv(t, fakellm.Reply{Text: "one"}, fakellm.Reply{Text: "two"})
	ruleFile(t, e.Workspace, "api/AGENTS.md", "API policy")
	s, ev := preparedSession(t, preparedConfig(e), e.settings().WithMode(approval.ModeWorkspace), "")
	send(t, s, ev, strings.Repeat("x", 300)+"/noise and api/main.go")
	ruleFile(t, e.Workspace, "api/AGENTS.md", "new API rules")
	send(t, s, ev, "continue")
	req := e.llm.Requests()
	require.Len(t, req, 2)
	assert.Contains(t, strings.Join(req[0].DeveloperTexts, "\n"), "API policy")
	assert.Contains(t, strings.Join(req[1].DeveloperTexts, "\n"), "new API rules")
}

func TestPatchRulesNewEmptyDirectory(t *testing.T) {
	for _, tc := range []struct {
		name string
		rule bool
	}{{"empty directory", false}, {"new rule", true}} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t, applyPatch(apiPatch)...)
			dir := filepath.Join(e.Workspace, "api")
			var once sync.Once
			embedded.BeforePatchWrite(t, func() {
				once.Do(func() {
					assert.NoError(t, os.MkdirAll(dir, 0700))
					if tc.rule {
						assert.NoError(t, os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte("apply new rule"), 0600))
					}
				})
			})
			s, ev := preparedSession(t, preparedConfig(e), e.settings().WithMode(approval.ModeWorkspace), "")
			send(t, s, ev, "add a file")
			file := filepath.Join(dir, "new.go")
			if tc.rule {
				assert.NoFileExists(t, file)
				assert.Contains(t, strings.Join(e.llm.Requests()[1].ToolOutputs, "\n"), "Instructions changed")
			} else {
				assert.Equal(t, "package api\n", readFile(t, file))
			}
		})
	}
}

func TestPatchRulesCompactBeforeRetry(t *testing.T) {
	t.Parallel()

	for _, trigger := range []string{"manual", "auto"} {
		t.Run(trigger, func(t *testing.T) {
			gate := make(chan struct{})
			release := sync.OnceFunc(func() { close(gate) })
			defer release()
			next := applyPatch(apiPatch)[0]
			initial := next
			initial.Gate = gate
			if trigger == "auto" {
				initial.InputTokens = 9500
			}
			e := newEnv(t, initial, fakellm.Reply{Text: "summary without rules"}, next, fakellm.Reply{Text: "done"}, fakellm.Reply{Text: "second summary"}, fakellm.Reply{Text: "again"})
			cfg := preparedConfig(e)
			if trigger == "auto" {
				cfg.Compaction, cfg.ContextWindow = compaction.Settings{Percent: 90}, 10000
			}
			ruleFile(t, e.Workspace, "api/AGENTS.md", "obsolete API rules")
			settings := e.settings().WithMode(approval.ModeWorkspace)
			s, ev := preparedSession(t, cfg, settings, "")
			_, err := s.Submit("add api/new.go")
			require.NoError(t, err)
			waitSeen(t, e.llm, 1)
			ruleFile(t, e.Workspace, "api/AGENTS.md", "new API rules")
			ruleFile(t, e.Workspace, "AGENTS.md", "current workspace rules")
			if trigger == "manual" {
				require.NoError(t, s.Compact())
			}
			release()
			ev.finished()
			ev.idle()
			id := s.ID()
			require.NoError(t, s.Close())
			reqs := e.llm.Requests()
			require.Len(t, reqs, 4)
			assert.Contains(t, strings.Join(reqs[0].DeveloperTexts, "\n"), "obsolete API rules")
			require.Contains(t, strings.Join(reqs[1].ToolOutputs, "\n"), "new API rules")
			require.Contains(t, reqs[2].UserTexts, summaryText("summary without rules"))
			assert.Empty(t, reqs[2].ToolOutputs)
			assert.FileExists(t, filepath.Join(e.Workspace, "api/new.go"))
			s, ev = preparedSession(t, cfg, settings, id)
			require.NoError(t, s.Compact())
			send(t, s, ev, "continue")
			requests := e.llm.Requests()
			require.Len(t, requests, 6)
			for _, i := range []int{2, 3, 5} {
				notes := strings.Join(requests[i].DeveloperTexts, "\n")
				assert.NotContains(t, notes, "obsolete API rules", "request %d", i)
				assert.Equal(t, 1, strings.Count(notes, "new API rules"), "request %d", i)
				assert.Equal(t, 1, strings.Count(notes, "current workspace rules"), "request %d", i)
			}
		})
	}
}

func TestPatchRulesStoredSpelling(t *testing.T) {
	t.Parallel()

	e := newEnv(t, applyPatch(apiPatch)...)
	ruleFile(t, e.Workspace, "api/AGENTS.md", "stored rule")
	name := "API"
	if _, err := os.Stat(filepath.Join(e.Workspace, name, "AGENTS.md")); os.IsNotExist(err) {
		name = "api" // On a case-sensitive filesystem only that directory applies.
	}
	s, ev := preparedSession(t, preparedConfig(e), e.settings().WithMode(approval.ModeWorkspace), "")
	send(t, s, ev, "edit "+name+"/new.go")
	req := e.llm.Requests()
	require.Len(t, req, 2)
	notes := strings.Join(req[0].DeveloperTexts, "\n")
	assert.Contains(t, notes, filepath.Join(e.Workspace, "api", "AGENTS.md"))
	assert.Equal(t, 1, strings.Count(notes, "stored rule"))
	assert.NotContains(t, strings.Join(req[1].ToolOutputs, "\n"), "apply_patch paused")
	assert.FileExists(t, filepath.Join(e.Workspace, "api", "new.go"))
}
