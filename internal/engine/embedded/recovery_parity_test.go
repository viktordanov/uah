package embedded_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/harness/operation"
	uaharness "github.com/viktordanov/uah-core/run/harness"

	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/testing/fakellm"
	"github.com/viktordanov/uah/testing/harnesstest"
)

// Leave the command's effect on disk and cut the journal before the first
// acknowledgement. Either runner may resume first. The other must see the
// very same outcome after another restart, without repeating the command.
func TestEmbedded_CommandRecoveryAcrossRunners(t *testing.T) {
	if testing.Short() {
		t.Skip("builds uah-core-runner")
	}
	t.Setenv("OPENAI_API_KEY", "test-key")
	bin := harnesstest.RealRunner(t)
	for _, first := range []string{"process", "embedded"} {
		t.Run(first, func(t *testing.T) {
			e := newEnv(t, fakellm.Reply{Commands: []string{"echo once >> counter; echo captured"}},
				fakellm.Reply{Text: "done"}, fakellm.Reply{Text: "recovered"}, fakellm.Reply{Text: "reopened"})
			s, ev := e.open(t, e.embedded(), "")
			ask(t, s, ev, "write one line")
			id := s.ID()
			require.NoError(t, s.Close())
			before := e.llm.Requests()
			require.Len(t, before, 2)
			require.Len(t, before[1].ToolOutputs, 1)
			require.Contains(t, before[1].ToolOutputs[0], "captured")
			path := filepath.Join(e.StateDir, "sessions", id+".session.jsonl")
			data, err := os.ReadFile(path)
			require.NoError(t, err)
			require.NoError(t, os.Truncate(path, int64(statusBoundary(t, data, operation.StatusReady))))

			proc := harnesstest.RunnerEngine(uaharness.Config{RunnerPath: bin, StateDir: e.StateDir, Getenv: e.getenv, KillGrace: time.Second})
			engines := []engine.Engine{proc, e.embedded()}
			if first == "embedded" {
				engines[0], engines[1] = engines[1], engines[0]
			}
			var result string
			for i, eng := range engines {
				resumed, events := e.open(t, eng, id)
				ask(t, resumed, events, "continue")
				require.NoError(t, resumed.Close())
				lines, err := os.ReadFile(filepath.Join(e.Workspace, "counter"))
				require.NoError(t, err)
				require.Equal(t, "once\n", string(lines))
				requests := e.llm.Requests()
				require.Len(t, requests, 3+i)
				outputs := requests[2+i].ToolOutputs
				require.Len(t, outputs, 1)
				if i == 0 {
					result = outputs[0]
					require.Contains(t, result, "outcome is unknown")
				} else {
					require.Equal(t, result, outputs[0])
				}
			}
		})
	}
}
