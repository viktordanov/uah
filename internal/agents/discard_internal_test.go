package agents

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"

	"github.com/viktordanov/uah-core/run/core"
	"github.com/viktordanov/uah-core/run/harness"

	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/testing/harnesstest"
)

func TestDiscardFailedSpawnCacheLease(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"fork", "submit", "preexisting", "replacement", "busy", "nonempty"} {
		t.Run(scenario, func(t *testing.T) {
			state := t.TempDir()
			dir := filepath.Join(state, "sessions")
			require.NoError(t, os.MkdirAll(dir, 0o700))
			m := New(Config{MaxDepth: 1})
			m.Bind(harnesstest.RunnerEngine(harness.Config{StateDir: state}), session.Options{SessionsDir: dir})
			defer m.Close()
			const parent = "parent"
			m.Attach(engine.AgentParent{SessionID: parent, Request: core.Request{Provider: "openai", Model: "gpt-test", Workspace: t.TempDir()}})
			parentLease := filepath.Join(dir, parent+".cache-use")
			require.NoError(t, os.WriteFile(parentLease, nil, 0o600))
			if scenario == "fork" {
				_, err := m.spawn(t.Context(), engine.AgentCall{ParentID: parent, CallID: "fork"}, spawnArgs{Message: "read", ForkContext: true})
				require.ErrorContains(t, err, "fork_context is not available")
			} else {
				id := session.NewSubagentID()
				path := filepath.Join(dir, id+".cache-use")
				if scenario == "preexisting" {
					require.NoError(t, os.WriteFile(path, nil, 0o600))
				}
				c, err := m.start(parent, id, Role{}, record{}, nil)
				require.NoError(t, err)
				require.FileExists(t, path)
				switch scenario {
				case "submit":
					require.NoError(t, c.s.Close())
					_, err = m.submit(c, "read", session.SendAfterRun)
					require.Error(t, err)
				case "replacement":
					require.NoError(t, os.Rename(path, path+".old"))
					require.NoError(t, os.WriteFile(path, nil, 0o600))
				case "nonempty":
					require.NoError(t, os.WriteFile(path, []byte("keep"), 0o600))
				case "busy":
					lock, err := os.Open(path)
					require.NoError(t, err)
					defer lock.Close()
					require.NoError(t, unix.Flock(int(lock.Fd()), unix.LOCK_SH|unix.LOCK_NB))
				}
				m.discard(c)
				require.FileExists(t, parentLease)
				if scenario != "submit" {
					assert.FileExists(t, path)
					return
				}
				assert.NoFileExists(t, path)
			}
			report, err := session.DiskUsage(t.Context(), state)
			require.NoError(t, err)
			require.Len(t, report.Sessions, 1, "discarded child should not appear in sessions du")
			assert.Equal(t, parent, report.Sessions[0].ID)
			assert.FileExists(t, parentLease)
		})
	}
}
