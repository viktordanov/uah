package embedded_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/engine/embedded"
	"github.com/viktordanov/uah/internal/persistent"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/testing/fakellm"
)

func latestLedger(t *testing.T, e *env, id string) string {
	t.Helper()
	records, corrupt, err := compaction.OpenLog(filepath.Join(e.StateDir, "sessions"), id).Records()
	require.NoError(t, err)
	require.Zero(t, corrupt)
	require.NotEmpty(t, records)
	rec := records[len(records)-1]
	require.NotNil(t, rec.Stats)
	assert.LessOrEqual(t, rec.Stats.LedgerTokens, int64(compaction.LedgerMaxTokens))
	requests := e.llm.Requests()
	assert.Contains(t, strings.Join(requests[len(requests)-1].UserTexts, "\n"), rec.Ledger)

	return rec.Ledger
}

// Both modes use a summary that omits everything. The first summary
// attempt fails, then the run compacts repeatedly, including after resume.
func TestEmbedded_ToolFactsAcrossCompactions(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name            string
		percent, cycles int
	}{{"manual", 0, 3}, {"automatic", 90, 10}} {
		t.Run(test.name, func(t *testing.T) {
			finish := fakellm.Reply{Text: "done", InputTokens: 250_000}
			replies := []fakellm.Reply{
				{Commands: []string{
					"echo attempt >> count; cat missing.go; echo TestForeground >&2; exit 2",
					"printf 'Exit code: 7\\n'",
					"printf x > written.go",
				}, Calls: []fakellm.Call{{Name: "Bash", Args: `{"command":"sleep 0.3; echo TestCodec; exit 1","background":true}`}}},
				shellCall("wait_shell", `{"shell_ids":["shell-1"]}`), finish,
				{Fail: 400, FailCode: "invalid_prompt"}, finish,
			}
			for range test.cycles {
				replies = append(replies, fakellm.Reply{Text: "omitted"}, finish)
			}
			e := newEnv(t, replies...)
			s, ev := e.open(t, e.compacting(test.percent), "")
			ask(t, s, ev, "start")
			first := e.llm.Requests()
			require.Len(t, first, 3)
			assert.Contains(t, strings.Join(first[2].ToolOutputs, "\n"), `"exit_code":1`)
			var original string
			for i := 0; i <= test.cycles; i++ {
				if i == 2 {
					id := s.ID()
					require.NoError(t, s.Close())
					s, ev = e.open(t, e.compacting(test.percent), id)
				}
				if test.percent == 0 {
					require.NoError(t, s.Compact())
				}
				ask(t, s, ev, fmt.Sprintf("continue %d", i))
				if i == 0 {
					_, done := compactions(ev.all)
					require.Len(t, done, 1)
					require.NotEmpty(t, done[0].Err)
					continue
				}
				got := latestLedger(t, e, s.ID())
				assert.Contains(t, got, "TestForeground")
				assert.Contains(t, got, "TestCodec")
				assert.Contains(t, got, "` exit 2")
				assert.Contains(t, got, "` exit 1")
				assert.Equal(t, 2, strings.Count(got, "` exit "), got)
				assert.NotContains(t, got, "exit 7")
				assert.NotContains(t, got, "Files read")
				assert.Contains(t, got, "Files mentioned:")
				assert.Contains(t, got, "written.go")
				assert.Contains(t, got, "missing.go")
				assert.Contains(t, got, filepath.Base(e.Workspace))
				if i == 1 {
					original = got
				} else {
					assert.Equal(t, original, got)
				}
			}
			count, err := os.ReadFile(filepath.Join(e.Workspace, "count"))
			require.NoError(t, err)
			assert.Equal(t, "attempt\n", string(count), "retries did not execute the command again")
			t.Logf("%d cycles, 2/2 failures, one execution, %d ledger tokens per request", test.cycles, compaction.ApproxTokens(original))
		})
	}
}

func TestEmbedded_ToolFactsRewindAndSuccessfulRerun(t *testing.T) {
	t.Parallel()

	check := fakellm.Reply{Commands: []string{"test -f fixed"}}
	e := newEnv(t, check, fakellm.Reply{Text: "broken"},
		fakellm.Reply{Text: "summary"}, fakellm.Reply{Text: "pending"},
		check, fakellm.Reply{Text: "passed"},
		fakellm.Reply{Text: "summary"}, fakellm.Reply{Text: "done"},
		fakellm.Reply{Text: "summary"}, fakellm.Reply{Text: "restored"},
	)
	s, ev := e.open(t, e.compacting(0), "")
	ask(t, s, ev, "first")
	require.NoError(t, s.Compact())
	ask(t, s, ev, "second")
	assert.Contains(t, latestLedger(t, e, s.ID()), "test -f fixed")
	require.NoError(t, os.WriteFile(filepath.Join(e.Workspace, "fixed"), nil, 0o600))
	rerun := send(t, s, ev, "verify")
	require.NoError(t, s.Compact())
	ask(t, s, ev, "finish")
	assert.Empty(t, latestLedger(t, e, s.ID()))
	require.NoError(t, s.Rewind(rerun))
	ev.until("rewound", isA[engine.Rewound])
	require.NoError(t, s.Compact())
	ask(t, s, ev, "new branch")
	assert.Contains(t, latestLedger(t, e, s.ID()), "test -f fixed")
}

func TestEmbedded_ToolFactsAppliedPatchesOnly(t *testing.T) {
	t.Parallel()

	e := newEnv(t,
		fakellm.Reply{Calls: []fakellm.Call{{Name: "apply_patch", Custom: true, Args: "*** Begin Patch\n*** Add File: ok.go\n+one\n+two\n*** End Patch"}}},
		fakellm.Reply{Calls: []fakellm.Call{{Name: "apply_patch", Custom: true, Args: "*** Begin Patch\n*** Delete File: missing.go\n*** End Patch"}}},
		fakellm.Reply{Text: "answer"}, fakellm.Reply{Compaction: "encrypted"}, fakellm.Reply{Text: "done"},
	)
	s, ev := e.open(t, e.remoteCompacting(), "")
	ask(t, s, ev, "patch")
	require.NoError(t, s.Compact())
	ask(t, s, ev, "more")
	got := latestLedger(t, e, s.ID())
	assert.Contains(t, got, "ok.go (new, +2)")
	assert.NotContains(t, got, "missing.go")
}

type factModes struct{}

func (factModes) Mode(string) (persistent.Mode, bool) {
	return persistent.Mode{Instructions: "PERSISTENT-INSTRUCTIONS"}, true
}

func (factModes) Fallback(string) string { return "high" }

func TestEmbedded_ToolFactsBackgroundNotificationInPersistentRun(t *testing.T) {
	t.Parallel()

	e := newEnv(t,
		shellCall("Bash", `{"command":"`+untilReleased("echo LateCodec; exit 9")+`","background":true}`),
		fakellm.Reply{Text: "started"}, fakellm.Reply{Text: "woken"},
		fakellm.Reply{Text: "omitted"}, fakellm.Reply{Text: "done"},
	)
	settings := e.settings()
	settings.Effort = session.EffortPersistent
	s, err := session.Open(context.Background(), e.compacting(0), session.Options{Settings: settings, Persistent: factModes{}})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	ev := &events{t: t, s: s}
	ask(t, s, ev, "start")
	e.release(t)
	require.Equal(t, "woken", ev.finished().Answer)
	ev.idle()
	require.NoError(t, s.Compact())
	ask(t, s, ev, "more")
	got := latestLedger(t, e, s.ID())
	assert.Contains(t, got, "LateCodec")
	assert.Contains(t, got, "` exit 9")
	requests := e.llm.Requests()
	assert.Contains(t, strings.Join(requests[len(requests)-1].DeveloperTexts, "\n"), "PERSISTENT-INSTRUCTIONS")
}

// The builder first shows a progress result, then the command finishes
// while the summarizer is held. A steer joins that summary with the
// late result in its request. The next compaction can cover those bytes. They must not stop automatic compaction after the first summary.
func TestEmbedded_ToolFactsLateDuringAutomaticSummary(t *testing.T) {
	t.Parallel()

	gate := make(chan struct{})
	e := newEnv(t,
		fakellm.Reply{InputTokens: 9500, Commands: []string{"i=0; while [ ! -f release ] && [ $i -lt 100 ]; do i=$((i+1)); sleep 0.05; done; printf '%10000s' x; echo LateResult; exit 5"}},
		fakellm.Reply{Text: "first summary", Gate: gate}, fakellm.Reply{Text: "answer", InputTokens: 9000},
		fakellm.Reply{Text: "next summary"}, fakellm.Reply{Text: "done"},
	)
	s, ev := e.open(t, embedded.New(embedded.Config{StateDir: e.StateDir, Provider: "openai", Getenv: e.getenv,
		Compaction: compaction.Settings{Percent: 90}, ContextWindow: 10000, WakeHold: 50 * time.Millisecond}), "")
	_, err := s.Submit("start")
	require.NoError(t, err)
	waitSeen(t, e.llm, 2)
	require.NoError(t, os.WriteFile(filepath.Join(e.Workspace, "release"), nil, 0o600))
	ev.until("late terminal", isA[core.ToolFinished])
	_, err = s.SteerNow("take the result into account")
	require.NoError(t, err)
	ev.until("joined request", isA[core.TurnStarted])
	close(gate)
	ev.finished()
	ev.idle()
	require.Equal(t, 0, countKind[engine.AutoCompactionStopped](ev.all))
	assert.NotContains(t, latestLedger(t, e, s.ID()), "LateResult")
	requests := e.llm.Requests()
	require.Len(t, requests, 3)
	assert.Contains(t, strings.Join(requests[2].UserTexts, "\n"), "LateResult", "sent once as an uncovered orphan")
	ask(t, s, ev, "continue")
	got := latestLedger(t, e, s.ID())
	assert.Contains(t, got, "LateResult")
	assert.Contains(t, got, "` exit 5")
}

func TestEmbedded_ToolFactsEditAcrossWorkspaces(t *testing.T) {
	t.Parallel()

	e := newEnv(t,
		fakellm.Reply{Calls: []fakellm.Call{{Name: "apply_patch", Custom: true, Args: "*** Begin Patch\n*** Add File: src/main.go\n+one\n*** End Patch"}}},
		fakellm.Reply{Text: "patched"}, fakellm.Reply{Text: "summary"}, fakellm.Reply{Text: "done"},
		fakellm.Reply{Commands: []string{"cat src/main.go"}}, fakellm.Reply{Text: "read"},
		fakellm.Reply{Text: "summary"}, fakellm.Reply{Text: "done"},
	)
	s, ev := e.open(t, e.compacting(0), "")
	ask(t, s, ev, "patch")
	require.NoError(t, s.Compact())
	ask(t, s, ev, "first")
	edited := filepath.Join(e.Workspace, "src/main.go")
	assert.Contains(t, latestLedger(t, e, s.ID()), edited+" (new, +1)")
	id := s.ID()
	require.NoError(t, s.Close())
	e.Workspace = t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(e.Workspace, "src"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(e.Workspace, "src/main.go"), []byte("other"), 0o600))
	s, ev = e.open(t, e.compacting(0), id)
	ask(t, s, ev, "look in the new workspace")
	assert.Contains(t, latestLedger(t, e, id), edited+" (new, +1)", "the saved ledger must work before another compaction")
	require.NoError(t, s.Compact())
	ask(t, s, ev, "second")
	got := latestLedger(t, e, id)
	assert.Contains(t, got, edited+" (new, +1)")
	assert.Contains(t, got, "Files mentioned: src/main.go")
}
