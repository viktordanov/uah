package embedded_test

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uagent/core"

	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/engine/embedded"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/testing/fakellm"
)

// Hold a real context probe open after the first request. The session
// must accept an interrupt before that probe (even a slow read with no
// cancellation support) returns. The next run takes any pending work.
func TestPreparedContextInterruptLivePreparation(t *testing.T) {
	for _, action := range []string{"steer", "clear"} {
		t.Run(action, func(t *testing.T) {
			response := make(chan struct{})
			finish := sync.OnceFunc(func() { close(response) })
			defer finish()
			e := newEnv(t, fakellm.Reply{Text: "waiting", Gate: response}, fakellm.Reply{Text: "done"})
			cfg := preparedConfig(e)
			var armed atomic.Bool
			entered, release := make(chan struct{}), make(chan struct{})
			resume := sync.OnceFunc(func() { close(release) })
			defer resume()
			cfg.Getenv = func(k string) string {
				if k == "SHELL" && armed.CompareAndSwap(true, false) {
					close(entered)
					<-release
				}

				return e.getenv(k)
			}
			settings := e.settings().WithMode(approval.ModeWorkspace)
			s, err := session.Open(t.Context(), embedded.New(cfg), session.Options{Interactive: true, Settings: settings})
			require.NoError(t, err)
			t.Cleanup(func() { _ = s.Close() })
			ev := &events{t: t, s: s}
			_, err = s.Submit("initial")
			require.NoError(t, err)
			waitSeen(t, e.llm, 1)
			armed.Store(true)
			done := make(chan error, 1)
			go func() {
				if action == "clear" {
					done <- s.Clear()
					return
				}
				_, err := s.SteerNow("pending")
				done <- err
			}()
			select {
			case <-entered:
			case <-time.After(waitTimeout):
				t.Fatal("no live context probe")
			}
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
