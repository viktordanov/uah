package agents

import (
	"fmt"
	"time"

	"github.com/viktordanov/uah/internal/engine"
)

// The embedded engine allows five seconds for its canceled model stream
// to settle before it emits ChildOutcomes. Give that event a chance to
// arrive, but never let an unresponsive session hold its parent's wait.
const stallGrace = 6 * time.Second

type stallStop struct {
	gen           int
	ready         chan struct{}
	timer         *time.Timer
	interrupts    int
	idle, expired bool
}

// stall asks the session to stop. The ordinary Idle event publishes the
// error after the ordered handoff. Neither Interrupt nor the event loop
// is guaranteed to return, so a separate deadline ends the parent's wait.
func (m *Manager) stall(c *child) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if c.closed || c.stopping != nil {
		return
	}
	if delay := c.stallDelay(time.Since(c.active), m.cfg.StallAfter); delay > 0 {
		c.quiet.Reset(delay)

		return
	}
	c.stalled = "stopped: no activity for " + minutes(m.cfg.StallAfter)
	stop := &stallStop{gen: c.gen, ready: make(chan struct{})}
	c.stopping = stop
	stop.timer = time.AfterFunc(stallGrace, func() { m.expireStall(c, stop) })
	m.interruptStall(c, stop)
}

// The first interrupt can arrive while a submission is still pending.
// Every late RunStarted needs an interrupt of its own. Count each one
// so no delayed interrupt can reach the next generation. Caller holds m.mu.
func (m *Manager) interruptStall(c *child, stop *stallStop) {
	stop.interrupts++
	session := c.s
	go func() {
		_ = session.InterruptOnce()
		m.mu.Lock()
		defer m.mu.Unlock()
		if c.stopping == stop {
			stop.interrupts--
			c.releaseStall()
		}
	}()
}

func (m *Manager) expireStall(c *child, stop *stallStop) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if c.stopping != stop || stop.expired || c.closed {
		return
	}
	stop.expired = true
	close(stop.ready)
	if stop.idle || stop.gen != c.gen {
		return
	}
	c.stalled += ". Shutdown timed out. Tool facts may be incomplete."
	c.status = Status{State: engine.AgentErrored, Message: c.stalled}
	m.notifyLocked(c)
}

// A follow-up cannot replace the stalled status before a waiting parent
// sees it or run under a delayed interrupt. All callers hold m.mu.
func (c *child) releaseStall() {
	stop := c.stopping
	if stop == nil {
		return
	}
	if !c.closed && (stop.interrupts != 0 || !stop.idle || c.deferredNote) {
		return
	}
	c.stopping = nil
	stop.timer.Stop()
	if !stop.expired {
		close(stop.ready)
	}
}

// awaitStall returns with the lock held. On timeout, retry only after
// the old run drains. No late result can belong to a newer generation.
func (m *Manager) awaitStall(c *child) error {
	for c.stopping != nil {
		stop := c.stopping
		m.mu.Unlock()
		<-stop.ready
		m.mu.Lock()
		if c.stopping == stop {
			return fmt.Errorf("agent with id %s is still stopping after a stall, try again later", c.id)
		}
	}
	if c.closed {
		return fmt.Errorf("agent with id %s is closed", c.id)
	}

	return nil
}

// stallDelay returns the time until the next check, or zero to stop
// the child. The caller holds its manager's lock.
func (c *child) stallDelay(quiet, after time.Duration) time.Duration {
	if quiet < after {
		return after - quiet
	}
	if c.gen == 0 || c.status.State != engine.AgentRunning || c.review || c.asking > 0 || len(c.waits) > 0 || c.stopCheck != 0 || c.s == nil {
		return after
	}

	return 0
}

// minutes is "20 minutes" for a whole number of them, else d as Go
// writes it.
func minutes(d time.Duration) string {
	if d%time.Minute != 0 {
		return d.String()
	}

	return fmt.Sprintf("%d minutes", d/time.Minute)
}

// run marks the child running with new work: no stall's error, and its
// stall clock restarted, since a session that stalled may send no event to
// restart it. It holds m.mu.
func (c *child) run(stallAfter time.Duration) {
	c.status, c.stalled, c.active = Status{State: engine.AgentRunning}, "", time.Now()
	if c.quiet != nil {
		c.quiet.Reset(stallAfter)
	}
}
