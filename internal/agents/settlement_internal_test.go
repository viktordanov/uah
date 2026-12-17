package agents

import (
	"context"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/session"
)

// HoldSettlement leaves the sender's final bookkeeping outstanding
// while the real session finishes. No additional event follows its Idle.
func (m *Manager) HoldSettlement(id string) func() {
	m.mu.Lock()
	defer m.mu.Unlock()
	c := m.children[id]
	c.sending++

	return sync.OnceFunc(func() { m.settle(c) })
}

func TestCompletionDuringWaitCancellation(t *testing.T) {
	for _, follow := range []bool{false, true} {
		name := "idle"
		if follow {
			name = "woken"
		}
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m := New(Config{})
				c := newChild("child", "owner", "", "Ada")
				defer c.cancel()
				c.gen = 1
				c.s = &session.Session{}
				m.children[c.id] = c
				var notes []string
				m.parents[c.parent] = engine.AgentParent{Inject: func(text string) (func(), bool) {
					notes = append(notes, text)
					return nil, true
				}}
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				done := make(chan error, 1)
				go func() {
					_, err := m.wait(ctx, c.parent, []string{c.id}, time.Minute)
					done <- err
				}()
				synctest.Wait()
				require.Equal(t, 1, c.waiters)
				fact := compaction.Outcome{CallID: "call", JobID: "job", Command: "build", Exit: new(2)}
				// Cancel a parked wait while the manager lock prevents
				// its deferred waiter decrement until after publication.
				m.mu.Lock()
				cancel()
				c.outcomes = []compaction.Outcome{fact}
				c.status = Status{State: engine.AgentCompleted, Message: "original"}
				m.notifyLocked(c)
				if follow {
					m.observe(c, core.RunStarted{})
					m.notifyLocked(c)
				}
				m.mu.Unlock()
				require.ErrorIs(t, <-done, context.Canceled)
				synctest.Wait()
				require.Len(t, notes, 1)
				require.Contains(t, notes[0], "original")
				require.Equal(t, []compaction.Outcome{fact}, engine.NotificationFacts(notes[0])[c.id])
				if follow {
					m.mu.Lock()
					c.status = Status{State: engine.AgentCompleted, Message: "next"}
					m.notifyLocked(c)
					m.mu.Unlock()
					synctest.Wait()
					require.Len(t, notes, 2)
					require.Contains(t, notes[1], "next")
					require.Empty(t, engine.NotificationFacts(notes[1]))
				}
			})
		})
	}
}

// An Idle observed while Send is in flight can refer to an earlier run.
// Subsequent work invalidates it even if the manager has already seen
// that work's queue event when the last send returns.
func TestIdleSettlementSuperseded(t *testing.T) {
	for _, event := range []core.Event{
		session.InputQueued{Input: core.UserInput{ID: "new"}},
		session.InputSent{IDs: []string{"new"}},
		core.RunStarted{},
	} {
		m := New(Config{})
		c := newChild("child", "owner", "", "Ada")
		c.gen, c.sending = 2, 1
		m.children[c.id] = c
		m.observe(c, session.Idle{})
		m.observe(c, event)
		m.settle(c)
		require.False(t, c.status.Final(), "%T superseded the old Idle", event)
		c.cancel()
	}
	m := New(Config{})
	c := newChild("second", "owner", "", "Ada")
	defer c.cancel()
	c.gen, c.sending = 2, 1
	m.children[c.id] = c
	m.observe(c, session.Idle{})
	c.pending["new"] = true // Send returned first
	m.settle(c)
	require.False(t, c.status.Final())
	m.observe(c, session.InputQueued{Input: core.UserInput{ID: "new"}})
	m.observe(c, core.RunStarted{})
	require.False(t, c.status.Final())
}

// Interrupting an already idle session produces no new Idle. Even if a
// stall expired while the last sender was settling, that observed Idle
// must release the stalled generation so the next send can proceed.
func TestIdleSettlementReleasesStall(t *testing.T) {
	for _, expired := range []bool{false, true} {
		m := New(Config{})
		c := newChild("child", "owner", "", "Ada")
		c.gen, c.sending = 1, 2
		m.children[c.id] = c
		m.observe(c, session.Idle{})
		c.stalled = "stalled"
		c.stopping = &stallStop{gen: 1, ready: make(chan struct{}), timer: time.NewTimer(stallGrace)}
		if expired {
			m.expireStall(c, c.stopping)
		}
		m.settle(c)
		require.NotNil(t, c.stopping)
		m.settle(c)
		require.Nil(t, c.stopping)
		require.Equal(t, engine.AgentErrored, c.status.State)
		require.Equal(t, c.gen, c.notified)
		c.cancel()
	}
}

func TestCompletionCompetingWaiters(t *testing.T) {
	for _, consume := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			m := New(Config{})
			c := newChild("child", "owner", "", "Ada")
			defer c.cancel()
			c.gen = 1
			c.s = &session.Session{}
			m.children[c.id] = c
			var notes []string
			m.parents[c.parent] = engine.AgentParent{Inject: func(text string) (func(), bool) {
				notes = append(notes, text)
				return nil, true
			}}
			type result struct {
				statuses map[string]Status
				err      error
			}
			park := func() (context.CancelFunc, <-chan result) {
				ctx, cancel := context.WithCancel(t.Context())
				done := make(chan result, 1)
				go func() {
					res, err := m.wait(ctx, c.parent, []string{c.id}, time.Minute)
					done <- result{res.Status, err}
				}()

				return cancel, done
			}
			cancelFirst, first := park()
			cancelOther, other := park()
			defer cancelOther()
			synctest.Wait()
			require.Equal(t, 2, c.waiters)
			m.mu.Lock()
			cancelFirst()
			if !consume {
				cancelOther()
			}
			c.outcomes = []compaction.Outcome{{CallID: "call", JobID: "job", Command: "build", Exit: new(2)}}
			c.status = Status{State: engine.AgentCompleted, Message: "done"}
			m.notifyLocked(c)
			m.mu.Unlock()
			require.ErrorIs(t, (<-first).err, context.Canceled)
			got := <-other
			synctest.Wait()
			require.Zero(t, c.waiters)
			if consume {
				require.NoError(t, got.err)
				require.Len(t, got.statuses[c.id].outcomes, 1)
				require.Empty(t, notes)
			} else {
				require.ErrorIs(t, got.err, context.Canceled)
				require.Len(t, notes, 1)
				require.Len(t, engine.NotificationFacts(notes[0])[c.id], 1)
			}
		})
	}
}

func TestFailedAutomaticWake(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := New(Config{})
		c := newChild("child", "owner", "", "Ada")
		defer c.cancel()
		c.s = &session.Session{}
		c.gen, c.notified = 1, 1
		c.status = Status{State: engine.AgentCompleted, Message: "original", outcomes: []compaction.Outcome{{CallID: "old"}}}
		m.children[c.id] = c
		var notes []string
		m.parents[c.parent] = engine.AgentParent{Inject: func(text string) (func(), bool) { notes = append(notes, text); return nil, true }}
		// A notification-only start fails no user input and emits no RunStarted.
		for _, e := range []core.Event{session.InputSent{IDs: []string{session.InjectedIDPrefix + "a"}}, session.Notice{Level: session.LevelError, StartFailed: true, Message: "automatic wake refused"}, session.Idle{}, session.Idle{}} {
			m.mu.Lock()
			if changed, _ := m.observe(c, e); changed {
				m.notifyLocked(c)
			}
			m.mu.Unlock()
		}
		synctest.Wait()
		require.Equal(t, 2, c.gen)
		require.Equal(t, engine.AgentErrored, c.status.State)
		require.Contains(t, c.status.Message, "automatic wake refused")
		require.Empty(t, c.status.outcomes)
		require.Len(t, notes, 1)
		require.Contains(t, notes[0], "automatic wake refused")
	})
}

func TestFailedStartPreservesPublishedStall(t *testing.T) {
	m := New(Config{})
	c := newChild("child", "owner", "", "Ada")
	defer c.cancel()
	c.stalled = "frozen"
	c.status = Status{State: engine.AgentErrored, Message: c.stalled}
	c.gen, c.notified = 1, 1
	c.stopping = &stallStop{gen: 1, expired: true, timer: time.NewTimer(time.Minute)}
	m.observe(c, session.InputSent{IDs: []string{session.InjectedIDPrefix + "a"}})
	m.observe(c, session.Notice{Level: session.LevelError, Message: "late", StartFailed: true})
	changed, _ := m.observe(c, session.Idle{})
	require.False(t, changed)
	require.Equal(t, 1, c.gen)
	require.Equal(t, "frozen", c.status.Message)
	require.Nil(t, c.stopping)
}

func TestFailedStartBeforeIdle(t *testing.T) {
	m := New(Config{})
	c := newChild("child", "owner", "", "Ada")
	defer c.cancel()
	c.gen = 1
	c.status = Status{State: engine.AgentRunning}
	var end core.RunFinished
	end.Result.Status, end.Result.Answer = core.StatusOK, "previous"
	m.observe(c, end)
	// A queued run starts before the session has emitted its first Idle.
	m.observe(c, session.InputSent{IDs: []string{"next"}})
	m.observe(c, session.Notice{Level: session.LevelError, StartFailed: true, Message: "failed follow-up"})
	changed, _ := m.observe(c, session.Idle{})
	require.True(t, changed)
	require.Equal(t, 1, c.gen)
	require.Equal(t, engine.AgentErrored, c.status.State)
	require.Contains(t, c.status.Message, "failed follow-up")
}
