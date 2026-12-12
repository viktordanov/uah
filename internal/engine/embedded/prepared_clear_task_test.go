package embedded_test

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uagent/core"

	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/instructions"
	"github.com/viktordanov/uah/testing/fakellm"
)

func TestPreparedContextLiveClearTask(t *testing.T) {
	for _, action := range []string{"unchanged", "updated", "removed"} {
		t.Run(action, func(t *testing.T) {
			response := make(chan struct{})
			finish := sync.OnceFunc(func() { close(response) })
			defer finish()
			e := newEnv(t, waitingTool(response), fakellm.Reply{Text: "done"}, fakellm.Reply{Text: "again"})
			path := ruleFile(t, e.Workspace, "api/AGENTS.md", "original policy")
			ruleFile(t, e.Workspace, "docs/AGENTS.md", "obsolete policy")
			cfg, armSteer, waitSteer, resumeSteer := gatedProbe(t, e)
			defer resumeSteer()
			armClear, waitClear, resumeClear := gateProbe(t, &cfg)
			defer resumeClear()
			settings := e.settings().WithMode(approval.ModeWorkspace)
			s, ev := openInteractivePrepared(t, cfg, settings)
			_, err := s.Submit("read docs/item.md")
			require.NoError(t, err)
			waitSeen(t, e.llm, 1)
			ev.until("first turn", isA[core.TurnStarted])
			armSteer()
			_, err = s.SteerNow("read api/item.go")
			require.NoError(t, err)
			waitSteer()
			require.NoError(t, s.Clear())
			finish()
			ev.until("tool-result turn", isA[core.TurnStarted])
			armClear()
			resumeSteer()
			waitClear()
			ev.until("pending steer turn", isA[core.TurnStarted])
			switch action {
			case "updated":
				ruleFile(t, e.Workspace, "api/AGENTS.md", "replacement policy")
			case "removed":
				require.NoError(t, os.Remove(path))
			}
			resumeClear()
			require.Equal(t, core.StatusOK, ev.finished().Status)
			ev.idle()
			id := s.ID()
			require.NoError(t, s.Close())
			s, ev = preparedSession(t, cfg, settings, id)
			send(t, s, ev, "again")
			req := e.llm.Requests()
			require.Len(t, req, 3)
			assert.Equal(t, []string{"read api/item.go"}, req[1].UserTexts)
			for _, r := range req[1:] {
				notes := strings.Join(r.DeveloperTexts, "\n")
				assert.NotContains(t, notes, "obsolete policy")
				assert.Equal(t, action == "unchanged", strings.Count(notes, "original policy") == 1)
				assert.Equal(t, action == "updated", strings.Count(notes, "replacement policy") == 1)
				assert.LessOrEqual(t, strings.Count(notes, "policy"), 1)
			}
		})
	}
}

func TestPreparedContextAliasHeading(t *testing.T) {
	e := newEnv(t, fakellm.Reply{Text: "one"}, fakellm.Reply{Text: "two"}, fakellm.Reply{Text: "three"})
	ruleFile(t, e.Workspace, "AGENTS.md", "original policy")
	alias := filepath.Join(t.TempDir(), "alias")
	require.NoError(t, os.Symlink(e.Workspace, alias))
	cfg := preparedConfig(e)
	cfg.Sandbox.Workspace = alias
	cfg.InstructionScope.Root = e.Workspace
	file := filepath.Join(alias, "AGENTS.md")
	cfg.InstructionFiles = []string{file}
	cfg.HostPrompt = instructions.HostPrompt("custom", "## "+file+"\n\noriginal policy", "")
	settings := e.settings().WithMode(approval.ModeWorkspace)
	settings.Workspace, settings.SystemPrompt = alias, cfg.HostPrompt
	s, ev := preparedSession(t, cfg, settings, "")
	send(t, s, ev, "first")
	require.NoError(t, s.Clear())
	send(t, s, ev, "after clear")
	ruleFile(t, e.Workspace, "AGENTS.md", "changed policy")
	send(t, s, ev, "refresh")
	req := e.llm.Requests()
	require.Len(t, req, 3)
	for _, r := range req {
		assert.NotContains(t, strings.Join(r.DeveloperTexts, "\n"), "original policy")
	}
	assert.Equal(t, 1, strings.Count(strings.Join(req[2].DeveloperTexts, "\n"), "changed policy"))
}
