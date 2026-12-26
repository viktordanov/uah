package embedded_test

import (
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/engine/embedded"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/testing/fakellm"
)

// Execute each command once, outside the two replay paths, so they see
// identical real terminal records. The fake summary supplies no evidence.
func TestCheckpointToolReceipts(t *testing.T) {
	t.Parallel()

	command := "echo run >> attempts; test -f fixed || { cat reason >&2; exit 2; }"
	check := fakellm.Reply{Commands: []string{command, "printf 'Exit code: 7\\n'"}}
	apply := fakellm.Reply{Calls: []fakellm.Call{{Name: "apply_patch", Custom: true, Args: "*** Begin Patch\n*** Add File: proof.go\n+one\n+two\n*** End Patch"}}}
	omit := fakellm.Reply{Text: "omitted"}
	done := fakellm.Reply{Text: "done"}
	e := newEnv(t, check, apply, done, omit, done)
	ruleFile(t, e.Workspace, "reason", "TestP3Missing\n")
	s, ev := e.open(t, e.compacting(0), "")
	ask(t, s, ev, "verify and patch")
	require.NoError(t, s.Compact())
	ask(t, s, ev, "continue")
	id := s.ID()
	require.NoError(t, s.Close())
	initial := latestLedger(t, e, id)
	require.Contains(t, initial, "TestP3Missing")
	require.NotContains(t, initial, "exit 7")
	require.Contains(t, initial, "` exit 2")
	require.Contains(t, initial, "proof.go (new, +2)")
	seed := e.llm.Requests()
	require.Len(t, seed, 5)
	require.Len(t, seed[1].CallIDs, 2)
	require.Empty(t, seed[4].CallIDs)
	require.Empty(t, seed[4].ToolOutputs)
	proof := filepath.Join(e.Workspace, "proof.go")
	attempts := filepath.Join(e.Workspace, "attempts")
	require.Equal(t, "run\n", string(crossRead(t, attempts)))
	require.Equal(t, "one\ntwo\n", string(crossRead(t, proof)))
	ruleFile(t, e.Workspace, "proof.go", "later edit\n")
	ruleFile(t, e.Workspace, "reason", "unrelated contents\n")

	for _, phase := range []string{"pending", "resolved"} {
		if phase == "resolved" {
			// A fresh provider reuses the failed call's ID. This is a new,
			// non-overlapping call in the tail of the second checkpoint.
			ruleFile(t, e.Workspace, "fixed", "yes")
			e.llm = fakellm.New(t, fakellm.Reply{Commands: []string{command}}, done)
			hits := embedded.WatchCheckpointRestores(t, e.Workspace)
			s, ev = e.open(t, e.compacting(0), id)
			ask(t, s, ev, "verify again")
			require.NoError(t, s.Close())
			require.Equal(t, []bool{true}, hits())
			rerun := e.llm.Requests()
			require.Len(t, rerun, 2)
			require.Equal(t, seed[1].CallIDs[:1], rerun[1].CallIDs)
		}
		compareCheckpoint(t, e, id, 1, func(_ bool) {
			e.llm.Script(omit, done)
			s, ev := e.open(t, e.compacting(0), id)
			require.NoError(t, s.Compact())
			ask(t, s, ev, "summarize "+phase)
			require.NoError(t, s.Close())
			req := e.llm.Requests()
			require.Len(t, req, 2)
			require.Empty(t, req[1].ToolOutputs)
			ledger := latestLedger(t, e, id)
			require.Equal(t, 1, strings.Count(ledger, "proof.go (new, +2)"))
			require.NotContains(t, ledger, "exit 7")
			require.Equal(t, "later edit\n", string(crossRead(t, proof)))
			if phase == "pending" {
				require.Equal(t, initial, ledger)
				require.Equal(t, "run\n", string(crossRead(t, attempts)))
			} else {
				require.NotContains(t, ledger, "TestP3Missing")
				require.NotContains(t, ledger, "` exit 2")
				require.Equal(t, "run\nrun\n", string(crossRead(t, attempts)))
			}
		})
	}
}

// The first summary is already running when the command exits and a
// steer joins. The saved prefix must leave that real terminal receipt
// in the tail so it is recorded once at the next automatic compaction.
func TestCheckpointLateAutomaticReceipt(t *testing.T) {
	t.Parallel()

	gate := make(chan struct{})
	release := sync.OnceFunc(func() { close(gate) })
	defer release()
	e := newEnv(t,
		fakellm.Reply{InputTokens: 9500, Commands: []string{
			"echo once >> attempts; i=0; while [ ! -f release ] && [ $i -lt 100 ]; do i=$((i+1)); sleep 0.05; done; printf '%10000s' x; echo LateP3Receipt; exit 5",
		}},
		fakellm.Reply{Text: "first summary", Gate: gate},
		fakellm.Reply{Text: "answer", InputTokens: 9100},
	)
	cfg := preparedConfig(e)
	cfg.Compaction, cfg.ContextWindow = compaction.Settings{Percent: 90}, 10000
	cfg.WakeHold = 50 * time.Millisecond
	start := func(id string) (*session.Session, *events) {
		return preparedSession(t, cfg, e.settings().WithMode(approval.ModeWorkspace), id)
	}
	s, ev := start("")
	_, err := s.Submit("start")
	require.NoError(t, err)
	waitSeen(t, e.llm, 2)
	ruleFile(t, e.Workspace, "release", "ready")
	ev.until("late terminal", isA[core.ToolFinished])
	_, err = s.SteerNow("take the result into account")
	require.NoError(t, err)
	ev.until("joined request", isA[core.TurnStarted])
	release()
	require.Equal(t, core.StatusOK, ev.finished().Status)
	ev.idle()
	id := s.ID()
	require.NoError(t, s.Close())
	require.NotContains(t, latestLedger(t, e, id), "LateP3Receipt")
	req := e.llm.Requests()
	require.Len(t, req, 3)
	require.Contains(t, strings.Join(req[2].UserTexts, "\n"), "LateP3Receipt")
	ruleFile(t, e.Workspace, "nested/AGENTS.md", "apply P3 rule here")
	compareCheckpoint(t, e, id, 1, func(_ bool) {
		e.llm.Script(fakellm.Reply{Text: "second summary"}, fakellm.Reply{Text: "done"})
		s, ev := start(id)
		send(t, s, ev, "continue in nested/path.go")
		require.NoError(t, s.Close())
		req := e.llm.Requests()
		require.Len(t, req, 2)
		require.Contains(t, strings.Join(req[1].DeveloperTexts, "\n"), "apply P3 rule here")
		ledger := latestLedger(t, e, id)
		require.Contains(t, ledger, "LateP3Receipt")
		require.Equal(t, 1, strings.Count(ledger, "` exit 5"))
		require.Equal(t, "once\n", string(crossRead(t, filepath.Join(e.Workspace, "attempts"))))
	})
}

// Typed refusal frames are the only copy of a changed directory rule if
// a live summary covers the result before the next task. Replay the very
// same bytes with and without a checkpoint while the file is unreadable.
func TestCheckpointPatchNotice(t *testing.T) {
	t.Parallel()

	gate := make(chan struct{})
	release := sync.OnceFunc(func() { close(gate) })
	defer release()
	attempt := applyPatch(apiPatch)[0]
	attempt.Gate = gate
	e := newEnv(t, attempt, fakellm.Reply{Text: "summary"}, fakellm.Reply{Text: "paused"})
	cfg := preparedConfig(e)
	ruleFile(t, e.Workspace, "api/AGENTS.md", "old API rules")
	s, ev := preparedSession(t, cfg, e.settings().WithMode(approval.ModeWorkspace), "")
	_, err := s.Submit("add api/new.go")
	require.NoError(t, err)
	waitSeen(t, e.llm, 1)
	ruleFile(t, e.Workspace, "api/AGENTS.md", "verified API rules")
	require.NoError(t, s.Compact())
	release()
	require.Equal(t, core.StatusOK, ev.finished().Status)
	ev.idle()
	id := s.ID()
	require.NoError(t, s.Close())
	ruleFile(t, e.Workspace, "api/AGENTS.md", "\xff")
	compareCheckpoint(t, e, id, 2, func(_ bool) {
		e.llm.Script(fakellm.Reply{Text: "next"}, fakellm.Reply{Text: "updated summary"}, fakellm.Reply{Text: "done"})
		s, ev := preparedSession(t, cfg, e.settings().WithMode(approval.ModeWorkspace), id)
		send(t, s, ev, "continue")
		require.NoError(t, s.Compact())
		send(t, s, ev, "again")
		require.NoError(t, s.Close())
		req := e.llm.Requests()
		require.Len(t, req, 3)
		for _, i := range []int{0, 2} {
			notes := strings.Join(req[i].DeveloperTexts, "\n")
			require.NotContains(t, notes, "old API rules")
			require.Equal(t, 1, strings.Count(notes, "verified API rules"))
			require.Contains(t, notes, "Could not check task instructions")
		}
		require.NoFileExists(t, filepath.Join(e.Workspace, "api/new.go"))
	})
}
