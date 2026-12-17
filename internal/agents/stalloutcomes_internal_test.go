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

// delayedOutcomes holds just the first real handoff before the session
// receives it. The model, tools, interrupt and session loop are unchanged.
type delayedOutcomes struct {
	engine.Engine
	once             sync.Once
	arrived, release chan struct{}
}

func (d *delayedOutcomes) Start(ctx context.Context, req core.Request, opts engine.Options, sink core.Sink) (engine.Run, error) {
	return d.Engine.Start(ctx, req, opts, func(e core.Event) {
		if _, ok := e.(engine.ChildOutcomes); ok {
			d.once.Do(func() {
				close(d.arrived)
				<-d.release
			})
		}
		sink(e)
	})
}

// DelayOutcomes must be called after Bind and before spawning a child.
func (m *Manager) DelayOutcomes() (<-chan struct{}, func()) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d := &delayedOutcomes{Engine: m.eng, arrived: make(chan struct{}), release: make(chan struct{})}
	m.eng = childEngine{d}

	return d.arrived, sync.OnceFunc(func() { close(d.release) })
}

// StallDeadline captures the actual timer callback for deterministic
// expiration and stale-callback checks. No change to production timing.
func (m *Manager) StallDeadline(id string) func() {
	m.mu.Lock()
	defer m.mu.Unlock()
	c := m.children[id]
	if c == nil || c.stopping == nil {
		return nil
	}
	stop := c.stopping

	return func() { m.expireStall(c, stop) }
}

// Simulate the last wait timing out just as Idle freezes the stalled
// generation. It never unheld the result, so the parent still needs a note.
func TestStallCanceledWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := New(Config{})
		c := newChild("child", "owner", "", "Ada")
		defer c.cancel()
		c.gen, c.waiters = 1, 1
		c.status = Status{State: engine.AgentErrored, Message: "stalled"}
		c.outcomes = []compaction.Outcome{{CallID: "call", JobID: "job", Command: "build", Exit: new(2)}}
		c.stopping = &stallStop{gen: 1, ready: make(chan struct{}), timer: time.NewTimer(stallGrace), idle: true}
		m.children[c.id] = c
		var notes []string
		m.parents[c.parent] = engine.AgentParent{Inject: func(note string) (func(), bool) {
			notes = append(notes, note)

			return nil, true
		}}
		m.notify(c)
		synctest.Wait()
		require.Empty(t, notes)
		require.NotNil(t, c.stopping)
		m.mu.Lock()
		m.leaveWait(c)
		m.mu.Unlock()
		synctest.Wait()
		require.Nil(t, c.stopping)
		require.Len(t, notes, 1)
		require.Equal(t, c.status.outcomes, engine.NotificationFacts(notes[0])[c.id])
		require.Empty(t, c.reported().outcomes, "the live notification already delivered the facts")
	})
}

func TestStallHeldNoteGeneration(t *testing.T) {
	for _, late := range []bool{false, true} {
		m := New(Config{})
		c := newChild("child", "owner", "", "Ada")
		c.gen = 1
		withdrawn := false
		withdraw := func() { withdrawn = true }
		if !late {
			m.hold(c, 1, withdraw, false)
		}
		c.gen++
		require.Nil(t, c.unhold(), "a newer wait must leave the stalled generation's notification alone")
		if late {
			m.hold(c, 1, withdraw, false)
		}
		require.False(t, withdrawn)
		m.hold(c, 2, withdraw, false)
		require.True(t, withdrawn, "a matching wait still withdraws its notification")
		c.cancel()
	}
}

func (m *Manager) StallInterrupted(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	c := m.children[id]
	return c != nil && c.stopping != nil && c.stopping.interrupts == 0
}

func TestStallStartsAtFirstSubmission(t *testing.T) {
	t.Parallel()
	c := newChild("id", "parent", "role", "agent")
	c.s = &session.Session{}
	c.status.State = engine.AgentRunning
	require.Equal(t, time.Second, c.stallDelay(3*time.Second, time.Second), "fork or SubagentStart hook still running")
	c.gen++
	require.Zero(t, c.stallDelay(3*time.Second, time.Second))
}
