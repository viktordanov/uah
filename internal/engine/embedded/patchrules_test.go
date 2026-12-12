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
	"github.com/viktordanov/uah/internal/engine/embedded"
	"github.com/viktordanov/uah/testing/fakellm"
)

const apiPatch = "*** Add File: api/new.go\n+package api"

func TestPatchRulesAlreadyInPrompt(t *testing.T) {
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
