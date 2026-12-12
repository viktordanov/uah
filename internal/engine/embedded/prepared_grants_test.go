package embedded_test

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/testing/fakellm"
	"github.com/viktordanov/uah/testing/harnesstest"
)

// A patch approval and a directory replacement both change the command
// policy without touching the permission mode. Hold real tool results so
// the grant changes at a known request, including after a fresh baseline.
func TestPreparedContextLiveGrant(t *testing.T) {
	skipWithoutSandbox(t)
	for _, revoke := range []string{"same turn", "next task", "after clear"} {
		t.Run(revoke, func(t *testing.T) {
			parent := harnesstest.OutsideDir(t, "uah-prepared-grant-")
			dir := filepath.Join(parent, "approved")
			require.NoError(t, os.Mkdir(dir, 0o700))
			root, err := filepath.EvalSymlinks(dir)
			require.NoError(t, err)
			patch := applyPatch("*** Add File: " + filepath.Join(root, "one.txt") + "\n+one")[0]
			var gates [3]chan struct{}
			var release [3]func()
			for i := range gates {
				gates[i] = make(chan struct{})
				release[i] = sync.OnceFunc(func() { close(gates[i]) })
				defer release[i]()
			}
			e := newEnv(t, patch, waitingTool(gates[0]), waitingTool(gates[1]), fakellm.Reply{Text: "done"}, waitingTool(gates[2]), fakellm.Reply{Text: "again"}, fakellm.Reply{Text: "stable"})
			cfg := preparedConfig(e)
			cfg.Approver = approval.New(approval.Config{})
			var probes atomic.Int32
			getenv := cfg.Getenv
			cfg.Getenv = func(key string) string {
				if key == "SHELL" {
					probes.Add(1)
				}
				return getenv(key)
			}
			s, ev := openInteractivePrepared(t, cfg, e.settings().WithMode(approval.ModeWorkspace))
			_, err = s.Submit("apply the patch")
			require.NoError(t, err)
			ask := ev.until("ApprovalRequested", isA[session.ApprovalRequested]).(session.ApprovalRequested)
			require.Equal(t, root, ask.GrantRoot)
			require.NoError(t, s.Resolve(ask.ID, approval.ApproveGrant))
			waitSeen(t, e.llm, 2)
			require.FileExists(t, filepath.Join(root, "one.txt"))
			first := probes.Load()
			release[0]()
			waitSeen(t, e.llm, 3)
			assert.Equal(t, first, probes.Load(), "no probe for the next result under the same grant")
			if revoke == "same turn" {
				require.NoError(t, os.Rename(dir, dir+"-moved"))
			}
			release[1]()
			ev.finished()
			ev.idle()
			if revoke == "after clear" {
				require.NoError(t, s.Clear())
			}
			_, err = s.Submit("continue")
			require.NoError(t, err)
			waitSeen(t, e.llm, 5)
			if revoke != "same turn" {
				require.NoError(t, os.Rename(dir, dir+"-moved"))
			}
			release[2]()
			ev.finished()
			ev.idle()
			send(t, s, ev, "last")
			requests := e.llm.Requests()
			require.Len(t, requests, 7)
			assert.Equal(t, requests[1].DeveloperTexts, requests[2].DeveloperTexts)
			for i, r := range requests {
				granted := i > 0 && (i <= 2 || (i <= 4 && revoke != "same turn"))
				assert.Equal(t, granted, strings.Contains(toolDefs(r), root), "Bash request %d", i)
				require.NotEmpty(t, r.DeveloperTexts)
				latest := r.DeveloperTexts[len(r.DeveloperTexts)-1]
				assert.Equal(t, granted, strings.Contains(latest, root), "guidance request %d", i)
				if granted {
					assert.Equal(t, 1, strings.Count(strings.Join(r.DeveloperTexts, "\n"), root), "request %d", i)
				}
			}
			revoked := 5
			if revoke == "same turn" {
				revoked = 3
			}
			assert.Contains(t, strings.Join(requests[revoked].DeveloperTexts, "\n"), "No additional writable roots.")
		})
	}
}
