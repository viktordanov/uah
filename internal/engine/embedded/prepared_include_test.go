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
	"github.com/viktordanov/uah/testing/fakellm"
)

func TestPatchRulesIncludeChangedWhilePending(t *testing.T) {
	e := newEnv(t, applyPatch(apiPatch)...)
	ruleFile(t, e.Workspace, "api/AGENTS.md", "@outer.md")
	outer := ruleFile(t, e.Workspace, "api/outer.md", "@policy.md")
	ruleFile(t, e.Workspace, "api/policy.md", "verified policy")
	embedded.BeforePatchWrite(t, func() {
		assert.NoError(t, os.WriteFile(outer, []byte("@missing/../policy.md"), 0o600))
	})
	s, ev := preparedSession(t, preparedConfig(e), e.settings().WithMode(approval.ModeWorkspace), "")
	send(t, s, ev, "add api/new.go")
	assert.NoFileExists(t, filepath.Join(e.Workspace, "api/new.go"))
	req := e.llm.Requests()
	require.Len(t, req, 2)
	assert.Contains(t, strings.Join(req[0].DeveloperTexts, "\n"), "verified policy")
	output := strings.Join(req[1].ToolOutputs, "\n")
	assert.Contains(t, output, "could not recheck the instructions")
	assert.Contains(t, output, "cannot verify include")
}

// A new call cannot acknowledge an error in lieu of instructions. Keep
// the last verified rule through compaction and allow a fresh call on repair.
func TestPatchRulesUnreadableInclude(t *testing.T) {
	t.Parallel()

	for _, dir := range []string{"workspace", "api"} {
		t.Run(dir, func(t *testing.T) {
			attempt := applyPatch(apiPatch)[0]
			e := newEnv(t, fakellm.Reply{Text: "started"}, attempt, attempt, fakellm.Reply{Text: "blocked"}, fakellm.Reply{Text: "summary"}, fakellm.Reply{Text: "compacted"}, attempt, fakellm.Reply{Text: "done"})
			base := e.Workspace
			if dir == "api" {
				base = filepath.Join(base, dir)
			}
			ruleFile(t, base, "AGENTS.md", "@policy.md")
			original := ruleFile(t, base, "policy.md", "currently verified rule")
			s, ev := preparedSession(t, preparedConfig(e), e.settings().WithMode(approval.ModeWorkspace), "")
			send(t, s, ev, "inspect api/new.go")
			require.NoError(t, os.Remove(original))
			other := ruleFile(t, t.TempDir(), "other.md", "UNTRUSTED POLICY")
			require.NoError(t, os.Symlink(other, original))
			send(t, s, ev, "create api/new.go")
			target := filepath.Join(e.Workspace, "api/new.go")
			require.NoFileExists(t, target)
			require.NoError(t, s.Compact())
			send(t, s, ev, "continue")
			req := e.llm.Requests()
			require.Len(t, req, 6)
			for _, r := range req {
				assert.NotContains(t, strings.Join(r.DeveloperTexts, "\n"), "UNTRUSTED POLICY")
				assert.NotContains(t, strings.Join(r.ToolOutputs, "\n"), "UNTRUSTED POLICY")
			}
			require.Len(t, req[3].ToolOutputs, 2)
			for _, result := range req[3].ToolOutputs {
				assert.Contains(t, result, "could not check the instructions")
				assert.NotContains(t, result, "apply_patch paused")
			}
			last := strings.Join(req[5].DeveloperTexts, "\n")
			assert.Equal(t, 1, strings.Count(last, "currently verified rule"))
			assert.Contains(t, last, "cannot verify instruction link")
			require.NoError(t, os.Remove(original))
			ruleFile(t, base, "policy.md", "currently verified rule")
			send(t, s, ev, "create api/new.go now")
			assert.Equal(t, "package api\n", readFile(t, target))
		})
	}
}

func TestPatchRulesAbsoluteIncludeInWorktree(t *testing.T) {
	t.Parallel()

	for _, kind := range []string{"inside", "traversal", "protected", "outside"} {
		t.Run(kind, func(t *testing.T) {
			e := newEnv(t, applyPatch(apiPatch)...)
			parent := e.Workspace
			e.Workspace = filepath.Join(parent, ".codex", "worktrees", "project")
			policy := ruleFile(t, e.Workspace, "api/policy.md", "verified absolute include")
			switch kind {
			case "traversal":
				policy = filepath.Dir(policy) + "/missing/../policy.md"
			case "protected":
				policy = ruleFile(t, e.Workspace, "api/.agents/policy.md", "forbidden rule")
			case "outside":
				policy = ruleFile(t, parent, "outside.md", "forbidden rule")
			}
			ruleFile(t, e.Workspace, "api/AGENTS.md", "@"+policy)
			s, ev := preparedSession(t, preparedConfig(e), e.settings().WithMode(approval.ModeWorkspace), "")
			send(t, s, ev, "add api/new.go")
			req := e.llm.Requests()
			require.Len(t, req, 2)
			target := filepath.Join(e.Workspace, "api/new.go")
			first := strings.Join(req[0].DeveloperTexts, "\n")
			if kind == "inside" {
				assert.Contains(t, first, "verified absolute include")
				assert.FileExists(t, target)
			} else {
				assert.NotContains(t, first, "forbidden rule")
				assert.NotContains(t, first, "verified absolute include")
				assert.Contains(t, first, "Could not check task instructions")
				assert.NoFileExists(t, target)
			}
		})
	}
}

func TestPatchRulesHiddenIncludeWhilePending(t *testing.T) {
	for _, dir := range []string{"", "api/"} {
		t.Run(dir+"approval", func(t *testing.T) {
			e := newEnv(t, applyPatch(apiPatch)...)
			cfg := preparedConfig(e)
			cfg.InstructionScope.MaxBytes = 7
			ruleFile(t, e.Workspace, dir+"AGENTS.md", "visible\n@docs/outer.md")
			ruleFile(t, e.Workspace, dir+"docs/outer.md", "@policy.md")
			policy := ruleFile(t, e.Workspace, dir+"docs/policy.md", "hidden original")
			embedded.BeforePatchWrite(t, func() {
				assert.NoError(t, os.WriteFile(policy, []byte("hidden revision"), 0o600))
			})
			s, ev := preparedSession(t, cfg, e.settings().WithMode(approval.ModeWorkspace), "")
			send(t, s, ev, "create api/new.go")
			req := e.llm.Requests()
			require.Len(t, req, 2)
			assert.NoFileExists(t, filepath.Join(e.Workspace, "api/new.go"))
			assert.Contains(t, strings.Join(req[1].ToolOutputs, "\n"), "Instructions changed")
			assert.Contains(t, strings.Join(req[0].DeveloperTexts, "\n"), "Truncated")
			for _, r := range req {
				assert.NotContains(t, strings.Join(r.DeveloperTexts, "\n"), "hidden original")
				assert.NotContains(t, strings.Join(r.ToolOutputs, "\n"), "hidden revision")
			}
		})
	}
}

func TestPatchRulesHiddenIncludeOptOut(t *testing.T) {
	t.Parallel()

	for _, mode := range []string{"instructions off", "preparation off", "enabled"} {
		t.Run(mode, func(t *testing.T) {
			e := newEnv(t, applyPatch(apiPatch)...)
			cfg := preparedConfig(e)
			cfg.InstructionScope.MaxBytes = 7
			cfg.ContextPreparation = mode != "preparation off"
			cfg.InstructionsOff = mode == "instructions off"
			ruleFile(t, e.Workspace, "api/AGENTS.md", "visible\n@missing.md")
			s, ev := preparedSession(t, cfg, e.settings().WithMode(approval.ModeWorkspace), "")
			send(t, s, ev, "create api/new.go")
			req := e.llm.Requests()
			require.Len(t, req, 2)
			target := filepath.Join(e.Workspace, "api/new.go")
			notes := strings.Join(req[0].DeveloperTexts, "\n")
			if mode == "enabled" {
				assert.NoFileExists(t, target)
				assert.Contains(t, notes, "Could not check task instructions")
				assert.Contains(t, strings.Join(req[1].ToolOutputs, "\n"), "could not check the instructions")
				return
			}
			assert.FileExists(t, target)
			assert.NotContains(t, notes, "missing.md")
			assert.NotContains(t, notes, "visible")
		})
	}
}
