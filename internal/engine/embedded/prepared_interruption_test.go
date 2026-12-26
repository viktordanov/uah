package embedded_test

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/engine/embedded"
	"github.com/viktordanov/uah/internal/instructions"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/testing/fakellm"
)

// Leave a real model response in the journal without any record of
// translating its patch. No prompt from a new run can cover that decision.
func TestPatchRulesInterruptedResponse(t *testing.T) {
	t.Parallel()

	for _, mode := range []string{"new engine with changed rules", "same engine with unchanged rules"} {
		t.Run(mode, func(t *testing.T) {
			reply := applyPatch("*** Add File: root.txt\n+answer")[0]
			e := newEnv(t, reply, fakellm.Reply{Text: "done"}, fakellm.Reply{Text: "check"}, reply, fakellm.Reply{Text: "done"})
			cfg := preparedConfig(e)
			settings := e.settings().WithMode(approval.ModeWorkspace)
			setRules := func(text string) {
				file := ruleFile(t, e.Workspace, "AGENTS.md", text)
				cfg.InstructionFiles = []string{file}
				cfg.HostPrompt = instructions.HostPrompt("custom", "## "+file+"\n\n"+text, "")
				settings.SystemPrompt = cfg.HostPrompt
			}
			setRules("initial project")
			engine := embedded.New(cfg)
			open := func(id string) (*session.Session, *events) {
				s, err := session.Open(t.Context(), engine, session.Options{ID: id, Resumed: id != "", Settings: settings})
				require.NoError(t, err)
				t.Cleanup(func() { _ = s.Close() })

				return s, &events{t: t, s: s}
			}
			s, ev := open("")
			send(t, s, ev, "add root.txt")
			id := s.ID()
			require.NoError(t, s.Close())
			path := filepath.Join(e.Workspace, "root.txt")
			require.NoError(t, os.Remove(path))
			journal := filepath.Join(e.StateDir, "sessions", id+".session.jsonl")
			raw, err := os.ReadFile(journal)
			require.NoError(t, err)
			status := bytes.Index(raw, []byte("\"Kind\":\"tool_call_status\""))
			require.Positive(t, status)
			cut := bytes.LastIndexByte(raw[:status], '\n') + 1
			require.Contains(t, string(raw[:cut]), "apply_patch")
			require.NoError(t, os.WriteFile(journal, raw[:cut], 0o600))
			if mode == "new engine with changed rules" {
				setRules("inspect before editing")
				engine = embedded.New(cfg)
			}
			s, ev = open(id)
			send(t, s, ev, "resume")
			require.NoFileExists(t, path)
			req := e.llm.Requests()
			require.Len(t, req, 3)
			require.Len(t, req[2].ToolOutputs, 1)
			send(t, s, ev, "apply a fresh patch")
			require.FileExists(t, path)
		})
	}
}
