package agents

import (
	"testing"
	"testing/synctest"

	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uagent/core"

	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/session"
)

// A coordinator can reject a wait after it has already been encoded.
// Preserve the original generation through a wake, close or another wait.
func TestWaitDelivery(t *testing.T) {
	for _, mode := range []string{"accepted", "canceled", "held canceled", "held accepted", "competing", "wake", "wake accepted", "close", "close accepted", "close before wait"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m := New(Config{})
				c := newChild("child", "owner", "", "Ada")
				defer c.cancel()
				c.s, c.gen = &session.Session{}, 1
				m.children[c.id] = c
				facts := []compaction.Outcome{{CallID: "c", JobID: "j", Command: "build", Exit: new(2)}}
				c.status, c.outcomes = Status{State: engine.AgentCompleted, Message: "original"}, facts
				held := mode == "held canceled" || mode == "held accepted"
				var notes []string
				var withdrawals int
				m.parents[c.parent] = engine.AgentParent{Inject: func(text string) (func(), bool) {
					notes = append(notes, text)
					return func() { withdrawals++ }, !held
				}}
				if !held {
					c.waiters++
				}
				m.notify(c)
				synctest.Wait()
				wait := func() func(bool) {
					var settle func(bool)
					out, err := m.Call(t.Context(), engine.AgentCall{Tool: ToolWait, ParentID: c.parent, Args: []byte(`{"targets":["child"]}`), OnDelivery: func(done func(bool)) { settle = done }})
					require.NoError(t, err)
					require.Contains(t, out, "tool_facts")
					require.NotNil(t, settle)
					return settle
				}
				closeChild := func() {
					c.s = nil // no session loop in this fixture
					m.closeTree(c)
					c.status = Status{State: engine.AgentShutdown}
				}
				if mode == "close before wait" {
					closeChild()
				} else {
					finish := wait()
					require.Zero(t, c.waited)
					synctest.Wait()
					require.Zero(t, withdrawals)
					switch mode {
					case "wake", "wake accepted":
						m.mu.Lock()
						m.observe(c, core.RunStarted{})
						c.status = Status{State: engine.AgentCompleted, Message: "new"}
						m.mu.Unlock()
					case "close", "close accepted":
						closeChild()
					case "competing":
						second := wait()
						finish(false)
						second(true)
						finish = nil
					}
					if finish != nil {
						finish(mode == "accepted" || mode == "held accepted" || mode == "wake accepted" || mode == "close accepted")
					}
				}
				if !held {
					m.mu.Lock()
					m.leaveWait(c)
					m.mu.Unlock()
				}
				synctest.Wait()
				if mode == "accepted" || mode == "competing" || mode == "wake accepted" || mode == "close accepted" {
					require.Empty(t, notes)
				} else {
					require.Len(t, notes, 1)
					require.Equal(t, facts, engine.NotificationFacts(notes[0])[c.id])
					require.Contains(t, notes[0], "original")
				}
				if mode == "held accepted" {
					require.Equal(t, 1, withdrawals)
				} else {
					require.Zero(t, withdrawals)
				}
				if c.gen > 1 {
					require.NotEqual(t, c.gen, c.waited)
				}
			})
		})
	}
}
