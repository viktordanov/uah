package embedded_test

import (
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/testing/fakellm"
)

// Hold a real context probe open after the first request. The session
// must accept an interrupt before that probe (even a slow read with no
// cancellation support) returns. The next run takes any pending work.
func TestPreparedContextInterruptLivePreparation(t *testing.T) {
	t.Parallel()

	for _, action := range []string{"steer", "clear"} {
		t.Run(action, func(t *testing.T) {
			response := make(chan struct{})
			finish := sync.OnceFunc(func() { close(response) })
			defer finish()
			e := newEnv(t, fakellm.Reply{Text: "waiting", Gate: response}, fakellm.Reply{Text: "done"})
			cfg, arm, wait, resume := gatedProbe(t, e)
			defer resume()
			settings := e.settings().WithMode(approval.ModeWorkspace)
			s, ev := openInteractivePrepared(t, cfg, settings)
			_, err := s.Submit("initial")
			require.NoError(t, err)
			waitSeen(t, e.llm, 1)
			arm()
			done := make(chan error, 1)
			go func() {
				if action == "clear" {
					done <- s.Clear()
					return
				}
				_, err := s.SteerNow("pending")
				done <- err
			}()
			wait()
			// TUI commands are serial: wait for acceptance, then change
			// mode and interrupt without releasing the context probe.
			select {
			case err := <-done:
				require.NoError(t, err)
			case <-time.After(5 * time.Second):
				t.Fatal("live preparation blocked the next TUI command")
			}
			stop := make(chan error, 1)
			var applied session.Applied
			go func() {
				var err error
				applied, err = s.SetSettings(settings.WithMode(approval.ModeReadOnly))
				if err == nil {
					err = s.Interrupt()
				}
				stop <- err
			}()
			select {
			case err := <-stop:
				require.NoError(t, err)
				assert.Equal(t, session.AppliedLive, applied)
			case <-time.After(5 * time.Second):
				t.Fatal("live context probe blocked a mode change or interrupt")
			}
			resume()
			assert.Equal(t, core.StatusInterrupted, ev.finished().Status)
			ev.idle()
			finish()
			send(t, s, ev, "next")
			req := e.llm.Requests()
			require.Len(t, req, 2)
			if action == "clear" {
				assert.Equal(t, []string{"next"}, req[1].UserTexts)
				assert.Len(t, req[1].DeveloperTexts, 1, "fresh baseline")
			} else {
				assert.Equal(t, []string{"initial", "pending", "next"}, req[1].UserTexts)
			}
		})
	}
}

// A live clear can be probing the shell while an earlier model response
// needs to record a patch refusal. Neither its decision nor a subsequent
// interrupt should have to wait for the probe.
func TestPreparedContextClearDuringPatch(t *testing.T) {
	t.Parallel()

	response := make(chan struct{})
	finish := sync.OnceFunc(func() { close(response) })
	defer finish()
	reply := applyPatch(apiPatch)[0]
	reply.Gate = response
	e := newEnv(t, reply, fakellm.Reply{Text: "done"})
	ruleFile(t, e.Workspace, "api/AGENTS.md", "review changes first")
	cfg, arm, wait, resume := gatedProbe(t, e)
	defer resume()
	s, ev := openInteractivePrepared(t, cfg, e.settings().WithMode(approval.ModeWorkspace))
	_, err := s.Submit("inspect the project")
	require.NoError(t, err)
	waitSeen(t, e.llm, 1)
	ev.until("first turn", isA[core.TurnStarted])
	arm()
	require.NoError(t, s.Clear())
	wait()
	finish()
	next := func(match func(core.Event) bool) core.Event {
		t.Helper()
		deadline := time.After(3 * time.Second)
		for {
			select {
			case e, ok := <-s.Events():
				require.True(t, ok)
				if match(e) {
					return e
				}
			case <-deadline:
				t.Fatal("coordinator waited for live clear I/O")
			}
		}
	}
	next(isA[core.TurnStarted])
	require.NoFileExists(t, filepath.Join(e.Workspace, "api/new.go"))
	require.NoError(t, s.Interrupt())
	result := next(isA[core.RunFinished]).(core.RunFinished)
	require.Equal(t, core.StatusInterrupted, result.Result.Status)
	resume()
	ev.idle()
	send(t, s, ev, "next")
	req := e.llm.Requests()
	require.Len(t, req, 2)
	assert.Equal(t, []string{"next"}, req[1].UserTexts)
	assert.Len(t, req[1].DeveloperTexts, 1, "interrupted clear takes effect on the next run")
}
