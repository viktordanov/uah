package agents

import (
	"sync"
	"time"

	"github.com/viktordanov/uagent/core"

	"github.com/viktordanov/uah/internal/engine"
)

// outbox delivers a parent's updates in order without making the sender
// wait: a parent whose session is busy then holds up only its own updates,
// never a child's event loop or another parent's updates. A goroutine
// drains it while it has work and ends when it is empty.
type outbox struct {
	mu      sync.Mutex
	queue   []func()
	running bool
}

// push adds a delivery; deliveries run one at a time in push order.
func (o *outbox) push(deliver func()) {
	o.mu.Lock()
	o.queue = append(o.queue, deliver)
	start := !o.running
	o.running = true
	o.mu.Unlock()
	if start {
		go o.drain()
	}
}

func (o *outbox) drain() {
	for {
		o.mu.Lock()
		if len(o.queue) == 0 {
			o.running = false
			o.mu.Unlock()

			return
		}
		deliver := o.queue[0]
		o.queue[0] = nil
		o.queue = o.queue[1:]
		o.mu.Unlock()
		deliver()
	}
}

// notify wakes the waiters and tells the parent. Updates reach the parent
// in the order their states were taken, through its outbox, so a busy
// parent never holds up the child.
func (m *Manager) notify(c *child) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.notifyLocked(c)
}

// Freeze the status and its outcomes before a new message can advance gen.
func (m *Manager) notifyLocked(c *child) {
	close(m.changed)
	m.changed = make(chan struct{})
	current := m.children[c.id] == c // not a closed child a resume replaced
	parent := m.parents[c.parent]
	update := engine.AgentUpdated{
		At: time.Now(), ID: c.id, Nickname: c.nickname, Role: c.role, State: c.status.State, Started: c.started,
		CallID: c.callID, Task: c.task, Model: c.model, Effort: c.effort, Forked: c.forked, Review: c.review,
	}
	if c.status.State == engine.AgentErrored {
		update.Message = c.status.Message
	}
	// The notification goes before the update: once the parent's session
	// shows the child ended, a message sent after that carries the note.
	m.completionNote(c, current)
	if parent.Emit != nil && current {
		m.outboxOf(c.parent).push(func() { parent.Emit(update) })
	}
	c.releaseStall()
}

func (m *Manager) sendNote(c *child, note string) {
	if inject := m.parents[c.parent].Inject; inject != nil {
		gen := c.gen
		c.noting = gen // a wait that finds the status now waits for hold
		m.outboxOf(c.parent).push(func() {
			withdraw, live := inject(note)
			m.hold(c, gen, withdraw, live)
		})
	}
}

// outboxOf is a parent's outbox. It holds m.mu.
func (m *Manager) outboxOf(parentID string) *outbox {
	o, ok := m.outboxes[parentID]
	if !ok {
		o = &outbox{}
		m.outboxes[parentID] = o
	}

	return o
}

// completionNote freezes this generation's facts and lets a pending wait
// take them. An actual wait result calls unhold. A timeout, cancellation
// or wait that returned a different child does not.
func (m *Manager) completionNote(c *child, current bool) {
	if !current || c.review || !c.status.Final() || c.status.State == engine.AgentShutdown || c.notified == c.gen {
		return
	}
	c.notified = c.gen
	c.status.outcomes, c.outcomes = c.outcomes, nil
	c.deferredNote = true
	if c.waiters == 0 {
		m.flushNote(c)
	}
}

// flushNote runs under the manager lock before the status can change.
// A wait only consumes the generation whose result it actually returned.
func (m *Manager) flushNote(c *child) {
	if !c.deferredNote {
		return
	}
	c.deferredNote = false
	if c.closed || c.waited == c.gen || m.children[c.id] != c {
		return
	}
	if note, err := engine.SubagentNotification(c.id, c.status, c.status.outcomes...); err == nil {
		m.sendNote(c, note)
	}
}

func (m *Manager) leaveWait(c *child) {
	c.waiters--
	if c.waiters == 0 {
		m.flushNote(c)
		c.releaseStall()
	}
}

// advance starts a generation under the manager lock. Even a waiter still
// present can no longer return the displaced answer. Deliver it now.
func (m *Manager) advance(c *child) {
	m.flushNote(c)
	c.gen++
}

// hold keeps the withdraw of gen's notification, or uses it if a wait
// returned that status; a notification that went into the parent's live
// run is not held.
func (m *Manager) hold(c *child, gen int, withdraw func(), live bool) {
	m.mu.Lock()
	returned := c.waited == gen
	switch {
	case live:
		c.told, withdraw = gen, nil
	case !returned && c.gen == gen:
		c.held, c.heldGen = withdraw, gen
	}
	if c.noting == gen {
		c.noting = 0
		close(m.changed) // wake the waits that held back for the decision
		m.changed = make(chan struct{})
	}
	m.mu.Unlock()
	if returned && withdraw != nil {
		withdraw()
	}
}

// unhold takes the held notification's withdraw, as a wait returns the status. It holds m.mu.
func (c *child) unhold() func() {
	var w func()
	if c.heldGen == c.gen {
		w = c.held
	}
	c.waited, c.held = c.gen, nil

	return w
}

// forward passes a child's tool events to the parent, for its detailed
// view, through the parent's outbox.
func (m *Manager) forward(c *child, e core.Event) {
	switch e.(type) {
	case core.ToolCalled, core.ToolStarted, core.ToolFinished:
	default:
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if emit := m.parents[c.parent].Emit; emit != nil {
		activity := engine.AgentActivity{At: e.OccurredAt(), ID: c.id, Event: e}
		m.outboxOf(c.parent).push(func() { emit(activity) })
	}
}
