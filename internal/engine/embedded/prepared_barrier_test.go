package embedded_test

import (
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/engine/embedded"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/testing/fakellm"
)

// A nonexistent shell produces a real tool result without needing a
// command, host sandbox or approval. Hold the model at that tool call.
func waitingTool(gate chan struct{}) fakellm.Reply {
	reply := shellCall("wait_shell", `{"shell_ids":["missing"],"timeout_ms":1}`)
	reply.Gate = gate

	return reply
}

func gatedProbe(t *testing.T, e *env) (embedded.Config, func(), func(), func()) {
	t.Helper()
	cfg := preparedConfig(e)
	arm, wait, resume := gateProbe(t, &cfg)

	return cfg, arm, wait, resume
}

func gateProbe(t *testing.T, cfg *embedded.Config) (func(), func(), func()) {
	t.Helper()
	getenv := cfg.Getenv
	var armed atomic.Bool
	entered, release := make(chan struct{}), make(chan struct{})
	resume := sync.OnceFunc(func() { close(release) })
	cfg.Getenv = func(k string) string {
		if k == "SHELL" && armed.CompareAndSwap(true, false) {
			close(entered)
			<-release
		}

		return getenv(k)
	}
	wait := func() {
		t.Helper()
		select {
		case <-entered:
		case <-time.After(waitTimeout):
			t.Fatal("live preparation did not reach the shell probe")
		}
	}

	return func() { armed.Store(true) }, wait, resume
}

func openInteractivePrepared(t *testing.T, cfg embedded.Config, settings session.Settings) (*session.Session, *events) {
	t.Helper()
	s, err := session.Open(t.Context(), embedded.New(cfg), session.Options{Interactive: true, Settings: settings})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })

	return s, &events{t: t, s: s}
}

func TestPreparedClearDuringStartup(t *testing.T) {
	t.Parallel()

	e := newEnv(t, fakellm.Reply{Text: "old answer"}, fakellm.Reply{Text: "fresh"})
	cfg, arm, wait, resume := gatedProbe(t, e)
	defer resume()
	s, ev := openInteractivePrepared(t, cfg, e.settings().WithMode(approval.ModeWorkspace))
	send(t, s, ev, "old context")
	arm()
	_, err := s.Submit("current task")
	require.NoError(t, err)
	wait()
	require.NoError(t, s.Clear())
	resume()
	require.Equal(t, core.StatusOK, ev.finished().Status)
	reqs := e.llm.Requests()
	require.Len(t, reqs, 2)
	require.NotContains(t, reqs[1].UserTexts, "old context")
	require.Contains(t, reqs[1].UserTexts, "current task")
}

func TestPreparedContextLiveClearBuiltTurn(t *testing.T) {
	t.Parallel()

	for _, action := range []string{"clear", "twice", "interrupt"} {
		t.Run(action, func(t *testing.T) {
			response := make(chan struct{})
			finish := sync.OnceFunc(func() { close(response) })
			defer finish()
			e := newEnv(t, waitingTool(response), fakellm.Reply{Text: "done"}, fakellm.Reply{Text: "after"})
			gitIn(t, e.Workspace, "init", "-q", "-b", "before")
			ruleFile(t, e.Workspace, "api/AGENTS.md", "obsolete scope")
			cfg, arm, wait, resume := gatedProbe(t, e)
			defer resume()
			settings := e.settings().WithMode(approval.ModeWorkspace)
			s, ev := openInteractivePrepared(t, cfg, settings)
			_, err := s.Submit("check api/a.go")
			require.NoError(t, err)
			waitSeen(t, e.llm, 1)
			ev.until("initial turn", isA[core.TurnStarted])
			gitIn(t, e.Workspace, "branch", "-m", "fresh")
			arm()
			require.NoError(t, s.Clear())
			wait()
			if action == "twice" {
				require.NoError(t, s.Clear())
			}
			finish()
			// TurnStarted follows the coordinator's Build. At this point
			// that exact request exists without the pending baseline.
			ev.until("tool-result turn", isA[core.TurnStarted])
			require.Len(t, e.llm.Requests(), 1)
			if action == "interrupt" {
				require.NoError(t, s.Interrupt())
				assert.Equal(t, core.StatusInterrupted, ev.finished().Status)
				ev.idle()
				require.Len(t, e.llm.Requests(), 1)
				resume()
				send(t, s, ev, "retry")
			} else {
				resume()
				assert.Equal(t, core.StatusOK, ev.finished().Status)
				ev.idle()
			}
			started, completed := compactions(ev.all)
			require.Len(t, started, 1)
			require.Len(t, completed, 1)
			assert.Equal(t, compaction.TriggerClear, completed[0].Trigger)
			require.Empty(t, completed[0].Err)
			id := s.ID()
			require.NoError(t, s.Close())
			s, ev = preparedSession(t, cfg, settings, id)
			send(t, s, ev, "again")
			req := e.llm.Requests()
			require.Len(t, req, 3)
			assert.Contains(t, strings.Join(req[0].DeveloperTexts, "\n"), "obsolete scope")
			for i, r := range req[1:] {
				assert.NotContains(t, r.UserTexts, "check api/a.go")
				assert.Empty(t, r.ToolOutputs)
				require.Equal(t, 1, len(r.DeveloperTexts), "fresh guidance exactly once in request %d", i+2)
				assert.Contains(t, r.DeveloperTexts[0], "Git branch: fresh")
				assert.NotContains(t, r.DeveloperTexts[0], "obsolete scope")
			}
		})
	}
}

func TestPreparedContextLiveModeBuiltTurn(t *testing.T) {
	t.Parallel()

	response, tool := make(chan struct{}), make(chan struct{})
	finish := sync.OnceFunc(func() { close(response) })
	defer finish()
	defer close(tool)
	e := newEnv(t, waitingTool(response), fakellm.Reply{Text: "superseded", Gate: tool}, fakellm.Reply{Text: "done"})
	cfg, arm, wait, resume := gatedProbe(t, e)
	defer resume()
	settings := e.settings().WithMode(approval.ModeWorkspace)
	s, ev := openInteractivePrepared(t, cfg, settings)
	_, err := s.Submit("initial")
	require.NoError(t, err)
	waitSeen(t, e.llm, 1)
	applied, err := s.SetSettings(settings.WithMode(approval.ModeReadOnly))
	require.NoError(t, err)
	require.Equal(t, session.AppliedLive, applied)
	arm()
	_, err = s.SteerNow("steer")
	require.NoError(t, err)
	wait()
	finish()
	// The tool-result request must send its own temporary correction,
	// without waiting for or claiming the steer's future note.
	waitSeen(t, e.llm, 2)
	resume()
	assert.Equal(t, core.StatusOK, ev.finished().Status)
	ev.idle()
	req := e.llm.Requests()
	require.Len(t, req, 3)
	assert.Equal(t, []string{"initial"}, req[1].UserTexts)
	assert.Equal(t, []string{"initial", "steer"}, req[2].UserTexts)
	for _, r := range req[1:] {
		assert.Len(t, r.ToolOutputs, 1)
		assert.Equal(t, 1, strings.Count(strings.Join(r.DeveloperTexts, "\n"), "Current permission mode: read-only."))
	}
}

func TestPreparedContextClearDuringPermissionProbe(t *testing.T) {
	t.Parallel()

	gate := make(chan struct{})
	release := sync.OnceFunc(func() { close(gate) })
	defer release()
	e := newEnv(t, waitingTool(gate), fakellm.Reply{Text: "done"})
	ruleFile(t, e.Workspace, "api/AGENTS.md", "obsolete scope")
	cfg, arm, wait, resume := gatedProbe(t, e)
	defer resume()
	settings := e.settings().WithMode(approval.ModeWorkspace)
	s, ev := openInteractivePrepared(t, cfg, settings)
	_, err := s.Submit("read api/old.go")
	require.NoError(t, err)
	waitSeen(t, e.llm, 1)
	applied, err := s.SetSettings(settings.WithMode(approval.ModeReadOnly))
	require.NoError(t, err)
	require.Equal(t, session.AppliedLive, applied)
	arm()
	release()
	wait()
	require.NoError(t, s.Clear())
	require.Len(t, e.llm.Requests(), 1)
	resume()
	require.Equal(t, core.StatusOK, ev.finished().Status)
	ev.idle()
	reqs := e.llm.Requests()
	require.Len(t, reqs, 2)
	require.NotContains(t, reqs[1].UserTexts, "read api/old.go")
	require.Empty(t, reqs[1].ToolOutputs)
	notes := strings.Join(reqs[1].DeveloperTexts, "\n")
	require.NotContains(t, notes, "obsolete scope")
	require.Len(t, reqs[1].DeveloperTexts, 1)
	require.NotContains(t, notes, "Sandbox: workspace-write")
	if strings.Contains(strings.Join(reqs[0].DeveloperTexts, "\n"), "Sandbox: workspace-write") {
		require.Contains(t, notes, "Sandbox: read-only")
	}
}

func TestPreparedContextModeDuringPermissionProbe(t *testing.T) {
	t.Parallel()

	gate := make(chan struct{})
	release := sync.OnceFunc(func() { close(gate) })
	defer release()
	e := newEnv(t, waitingTool(gate), fakellm.Reply{Text: "done"})
	cfg, arm, wait, resume := gatedProbe(t, e)
	defer resume()
	settings := e.settings().WithMode(approval.ModeReadOnly)
	s, ev := openInteractivePrepared(t, cfg, settings)
	_, err := s.Submit("check policy")
	require.NoError(t, err)
	waitSeen(t, e.llm, 1)
	applied, err := s.SetSettings(settings.WithMode(approval.ModeWorkspace))
	require.NoError(t, err)
	require.Equal(t, session.AppliedLive, applied)
	arm()
	release()
	wait()
	applied, err = s.SetSettings(settings)
	require.NoError(t, err)
	require.Equal(t, session.AppliedLive, applied)
	require.Len(t, e.llm.Requests(), 1)
	resume()
	require.Equal(t, core.StatusOK, ev.finished().Status)
	ev.idle()
	reqs := e.llm.Requests()
	require.Len(t, reqs, 2)
	require.Equal(t, reqs[0].DeveloperTexts, reqs[1].DeveloperTexts)
	require.Equal(t, reqs[0].ToolDefs, reqs[1].ToolDefs)
}
