package agents

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/hooks"
	"github.com/viktordanov/uah/internal/session"
)

// nicknames are given to children of roles without nickname candidates.
var nicknames = []string{
	"Ada", "Babbage", "Curie", "Darwin", "Euler", "Faraday", "Gauss", "Hopper",
	"Hypatia", "Kepler", "Lovelace", "Maxwell", "Noether", "Pascal", "Turing", "Volta",
}

// child is a spawned or resumed session. The manager's lock guards its
// fields.
type child struct {
	id, parent, role, nickname string
	s                          *session.Session
	status                     Status
	// started is when the child's current work began; opened when its
	// session opened in this process.
	started, opened time.Time
	closed          bool
	// forked is a child started with fork_context.
	forked bool
	// callID and task are the spawn call's ID and message; model and
	// effort the child's settings.
	callID, task, model, effort string
	// gen counts the messages sent. sending are the ones being submitted,
	// pending the ones submitted that the session has not queued yet, and
	// early the ones it queued before their submit returned, so an Idle from
	// before a message does not end the child's work.
	gen, sending int
	// deferredIdle is an Idle observed while sends settle. A later
	// input or run invalidates it before the last sender can apply it.
	deferredIdle bool
	// stopSent is an interrupt that came while a message was being sent:
	// the session had no run to stop yet, so settle stops the run the
	// message starts once the last send returns.
	stopSent bool
	// notified is the gen whose status and outcomes were frozen.
	// deferredNote lets a pending wait take that generation first.
	notified     int
	deferredNote bool
	delivery     *waitDelivery
	// waiters counts pending wait_agent calls. The last waiter releases
	// any notification whose batch did not fit in a wait result.
	waiters int
	// A wait can withdraw a held notification only for the generation
	// it actually returned. An earlier notification still carries its facts.
	held            func()
	heldGen, waited int
	// told is the gen whose notification went into the parent's live run,
	// so a wait that returns that status need not repeat its answer; noting
	// is the gen whose notification is on its way, until hold decides.
	told, noting   int
	pending, early map[string]bool
	// last is the last run's result; failed is a run that did not start;
	// cause is the last error the run reported, such as the provider's.
	last          *core.Result
	failed, cause string
	// answers are the answers of the runs since the child was last idle:
	// a message sent while it works starts another run, and its status
	// keeps every answer, not only the last.
	answers []string
	// outcomes are new commands and edits awaiting the parent's next
	// notification or wait result. They survive a stop hook's continuation.
	outcomes []compaction.Outcome
	// drain is set by close_agent before interrupting the run. The
	// watcher supplies the last batch after the event stream closes.
	drain chan []compaction.Outcome
	// asks ends the child's open approvals when it is interrupted or
	// closed; cancel ends it and a new one follows.
	asks   context.Context
	cancel context.CancelFunc
	// noteDue is the role note a resumed child's next message ends with:
	// the child was spawned while the note was in the system prompt
	// (hasNote).
	noteDue string
	// stopStreak counts SubagentStop hooks that kept the child going.
	stopStreak int
	// asking counts its approvals open in the parent, which keep a quiet
	// child from being stalled; stalled is why a stalled child was
	// stopped, its error until it is sent work again.
	asking  int
	stalled string
	// waits are its running wait_shell and advisor calls, by call ID,
	// which also keep it from being stalled: such a call sends no event
	// until it ends, by its timeout at the latest (max_wait, the
	// advisor's timeout).
	waits map[string]bool
	// stopping keeps new work behind the interrupted generation's handoff.
	stopping *stallStop
	// runGen owns ChildOutcomes between RunStarted and RunFinished.
	// Messages queued while a run works can already have advanced gen.
	runGen int
	// quiet fires when the child sent no event for cfg.StallAfter, counted
	// from active: its last event, or its last approval opened or answered.
	quiet  *time.Timer
	active time.Time
	// review marks a /review's reviewer (reviewagent.go), and stopReview
	// stops its review.
	// stopCheck is the generation whose SubagentStop hooks run (0: none).
	stopCheck  int
	review     bool
	stopReview context.CancelFunc
	// reserved counts the sends to a reviewer that are under way, from
	// before their interrupt; ending is set once its review decided to end,
	// after which no send reaches it.
	reserved int
	ending   bool
	// released wakes the review when a reservation ends.
	released chan struct{}
	// log are the session's events since it opened, and subs the views
	// that follow them (see watch.go).
	log  []core.Event
	subs []chan core.Event
}

func newChild(id, parent, role, nickname string) *child {
	c := &child{
		id: id, parent: parent, role: role, nickname: nickname, started: time.Now(), opened: time.Now(), status: Status{State: engine.AgentRunning},
		pending: map[string]bool{}, early: map[string]bool{}, waits: map[string]bool{},
	}
	c.asks, c.cancel = context.WithCancel(context.Background())

	return c
}

// cancelAsks ends the child's open approvals. It holds m.mu.
func (c *child) cancelAsks() {
	c.cancel()
	c.asks, c.cancel = context.WithCancel(context.Background())
}

// session is the child's session, nil before it has one.
func (c *child) session(m *Manager) *session.Session {
	m.mu.Lock()
	defer m.mu.Unlock()

	return c.s
}

// nickname picks the preferred name, or the first candidate, that no open
// child of the parent has. It holds m.mu.
func (m *Manager) nickname(parentID string, role Role, preferred string) string {
	used := map[string]bool{}
	for _, c := range m.children {
		if c.parent == parentID && !c.closed {
			used[c.nickname] = true
		}
	}
	if preferred != "" && !used[preferred] {
		return preferred
	}
	candidates := role.NicknameCandidates
	if len(candidates) == 0 {
		candidates = nicknames
	}
	for round := 1; ; round++ {
		for _, n := range candidates {
			if round > 1 {
				n = fmt.Sprintf("%s %d", n, round)
			}
			if !used[n] {
				return n
			}
		}
	}
}

// submit sends a child a message, reaching its live run when says
// (session.Session.Send), and marks it running. It returns the message's ID.
// The message is the parent model's (send_input), never the user's.
func (m *Manager) submit(c *child, message string, when session.When) (string, error) {
	return m.submitWithContext(c, message, len(message), when)
}

// submitUser sends a child a message the user wrote (AgentWatch.Send), so
// it carries the user's stamp.
func (m *Manager) submitUser(c *child, message string, when session.When) (string, error) {
	return m.submitAs(c, message, len(message), when, true)
}

// submitWithContext sends a message the parent model wrote, such as a
// spawn_agent task: it carries no user stamp.
func (m *Manager) submitWithContext(c *child, message string, userBytes int, when session.When) (string, error) {
	return m.submitAs(c, message, userBytes, when, false)
}

func (m *Manager) submitAs(c *child, message string, userBytes int, when session.When, user bool) (string, error) {
	m.mu.Lock()
	if err := m.awaitStall(c); err != nil {
		m.mu.Unlock()

		return "", err
	}
	if c.stalled != "" {
		when = session.SendNow
	}
	m.advance(c)
	c.sending++
	if c.status.Final() {
		c.started = time.Now()
	}
	c.run(m.cfg.StallAfter)
	if c.noteDue != "" {
		message, c.noteDue = message+"\n\n"+c.noteDue, ""
	}
	s := c.s
	m.mu.Unlock()
	m.notify(c)
	if m.beforeSubmit != nil {
		m.beforeSubmit(message)
	}
	send := s.SendWithContext
	if user {
		send = s.SendUser
	}
	in, err := send(message, userBytes, when)
	m.mu.Lock()
	if err == nil && !c.early[in.ID] {
		c.pending[in.ID] = true
	}
	delete(c.early, in.ID)
	m.mu.Unlock()
	m.settle(c)
	if err != nil {
		return "", fmt.Errorf("failed to send the agent the message: %w", err)
	}

	return in.ID, nil
}

// steerQueued sends a child's queued messages now, as ctrl+enter on an
// empty composer does for the main agent. A child a user interrupt left
// idle with its queue starts work again, so it is marked running, unless
// the run's start already did (woken, a new generation): that run may have
// ended meanwhile, and its final status stays.
func (m *Manager) steerQueued(c *child) error {
	m.mu.Lock()
	if err := m.awaitStall(c); err != nil {
		m.mu.Unlock()

		return err
	}
	c.sending++
	s, gen, wasFinal := c.s, c.gen, c.status.Final()
	m.mu.Unlock()
	n, err := s.SteerQueued()
	m.settle(c)
	if m.afterSteer != nil {
		m.afterSteer()
	}
	m.mu.Lock()
	resumed := n > 0 && wasFinal && c.status.Final() && c.gen == gen
	if resumed {
		m.advance(c)
		c.started = time.Now()
		c.run(m.cfg.StallAfter)
	}
	m.mu.Unlock()
	if err != nil {
		return fmt.Errorf("failed to send the agent its queued messages: %w", err)
	}
	if resumed {
		m.notify(c)
	}

	return nil
}

// settle ends one send. When it was the last and an interrupt came during
// the sends, it stops the run they started unless it already ended.
// The session may have been idle when the interrupt came.
func (m *Manager) settle(c *child) {
	m.mu.Lock()
	c.sending--
	stop := c.sending == 0 && c.stopSent && !c.closed
	var check *stopCheck
	if c.sending == 0 {
		c.stopSent = false
		if c.deferredIdle && len(c.pending) == 0 {
			// A fast session may already have emitted its only Idle.
			// Don't send a late interrupt into the next generation.
			stop = false
			var changed bool
			changed, check = m.idle(c)
			if changed {
				m.notifyLocked(c)
			}
		}
	}
	s := c.s
	m.mu.Unlock()
	if check != nil {
		go m.checkStop(c, *check)
	}
	if stop {
		go func() { _ = s.Interrupt() }() // never wait on a child's loop from the caller's
	}
}

// watch follows a child's events until its session closes, and stops it
// as stalled when it runs with none for cfg.StallAfter.
func (m *Manager) watch(c *child) {
	m.mu.Lock()
	c.active = time.Now()
	c.quiet = time.AfterFunc(m.cfg.StallAfter, func() { m.stall(c) })
	quiet := c.quiet
	m.mu.Unlock()
	defer quiet.Stop()
	for e := range c.s.Events() {
		quiet.Reset(m.cfg.StallAfter)
		m.mu.Lock()
		c.active = time.Now()
		if facts, ok := e.(engine.ChildOutcomes); ok {
			if !c.review && (!c.closed || c.drain != nil) && c.runGen > c.notified {
				c.outcomes = boundFacts(append(c.outcomes, facts.Outcomes...), factsBudget)
			}
			m.mu.Unlock()
			continue
		}
		c.trackWaits(e)
		changed, check := m.observe(c, e)
		c.record(e)
		if changed {
			m.notifyLocked(c)
		}
		m.mu.Unlock()
		if check != nil {
			go m.checkStop(c, *check)
		}
		m.forward(c, e)
	}
	m.mu.Lock()
	m.flushNote(c)
	c.closed = true
	c.releaseStall()
	if c.drain != nil {
		c.drain <- c.outcomes
		c.drain = nil
	}
	c.outcomes = nil
	c.status = Status{State: engine.AgentShutdown}
	c.endViews()
	c.log = nil // a closed child is not viewed; its runs stay on disk
	m.mu.Unlock()
	m.notify(c)
}

// woken marks a child running again when its session started a run on
// its own while it was done: a background shell's or its own subagent's
// end woke it. It is the child's work again, so a wait waits for it and
// its end is told. It holds m.mu.
func (m *Manager) woken(c *child) bool {
	if c.stopCheck != 0 && c.stopCheck == c.gen && !c.closed {
		// Woken while its SubagentStop hooks ran: a new generation, so the
		// check, which still holds the old one, cannot end the new work.
		m.advance(c)
		c.stopCheck = 0

		return false
	}
	if !c.status.Final() || c.closed || c.review || c.status.State == engine.AgentShutdown {
		return false
	}
	m.advance(c)
	c.started = time.Now()
	c.status, c.stalled = Status{State: engine.AgentRunning}, "" // on an event, which restarted the stall clock

	return true
}

// trackWaits keeps the child's running wait_shell and advisor calls. It
// holds m.mu.
func (c *child) trackWaits(e core.Event) {
	switch e := e.(type) {
	case core.ToolCalled:
		if e.Name == toolWaitShell || e.Name == engine.AdvisorToolName {
			c.waits[e.CallID] = true
		}
	case core.ToolFinished:
		delete(c.waits, e.CallID)
	case core.RunFinished:
		clear(c.waits)
	}
}

// observe folds one event into the child and reports whether its status
// changed, or the stop check to run before it does. It holds m.mu.
func (m *Manager) observe(c *child, e core.Event) (bool, *stopCheck) {
	switch e := e.(type) {
	case session.InputSent:
		c.deferredIdle = false
	case session.InputQueued:
		c.deferredIdle = false
		if c.pending[e.Input.ID] {
			delete(c.pending, e.Input.ID)
		} else {
			c.early[e.Input.ID] = true // or the session's own, such as a Stop hook's
		}
	case session.InputFailed:
		c.failed = e.Reason
	case core.RunnerError:
		c.cause = e.Message
	case core.RunFinished:
		c.runGen = 0
		r := e.Result
		c.last, c.failed = &r, ""
		if r.Status == core.StatusOK && strings.TrimSpace(r.Answer) != "" {
			c.answers = append(c.answers, r.Answer)
		}
	case session.Notice:
		if e.Level == session.LevelError {
			c.failed = e.Message
			if e.StartFailed && (c.stopping == nil || c.stopping.idle) {
				// An automatic wake can fail before RunStarted. Give its
				// error a generation, unless the old stall is still draining.
				// A chained start can also fail before the prior run's Idle.
				c.last = nil
				m.woken(c)
			}
		}
	case core.RunStarted:
		c.deferredIdle = false
		if stop := c.stopping; stop != nil && !stop.idle {
			// A stalled startup can report RunStarted after the deadline.
			c.runGen = stop.gen
			m.interruptStall(c, stop)

			return false, nil
		}
		changed := m.woken(c)
		c.runGen = c.gen

		return changed, nil
	case session.Idle:
		return m.idle(c)
	}

	return false, nil
}

// idle receives the ordered end of the last run, including any tool facts.
func (m *Manager) idle(c *child) (bool, *stopCheck) {
	if len(c.pending) > 0 || c.closed {
		return false, nil
	}
	c.deferredIdle = c.sending > 0
	if c.deferredIdle {
		return false, nil
	}
	if stop := c.stopping; stop != nil {
		stop.idle = true
	}
	status := c.final()
	c.last, c.failed, c.cause, c.answers = nil, "", "", nil
	clear(c.early)
	if c.review || c.status.Final() && c.notified == c.gen {
		// The review owns its own status. A stall past its deadline
		// has already published, so never overwrite that frozen status.
		c.releaseStall()

		return false, nil
	}
	if status.State == engine.AgentCompleted && m.tmpl.Hooks.Has(hooks.SubagentStop, "") {
		c.stopCheck = c.gen

		return false, &stopCheck{gen: c.gen, status: status}
	}
	c.status, c.stopStreak = status, 0

	return true, nil
}

// final is the status an idle child reports. It holds m.mu.
func (c *child) final() Status {
	switch {
	case c.stalled != "":
		return Status{State: engine.AgentErrored, Message: c.stalled}
	case c.last != nil && c.last.Status == core.StatusOK:
		return Status{State: engine.AgentCompleted, Message: strings.Join(c.answers, "\n\n")}
	case c.last != nil && c.last.Status == core.StatusInterrupted:
		return Status{State: engine.AgentInterrupted}
	case c.last != nil && c.cause != "":
		return Status{State: engine.AgentErrored, Message: readable(c.cause)}
	case c.last != nil:
		msg := strings.TrimSpace(fmt.Sprintf("the run ended with status %s. %s", c.last.Status, c.last.Answer))

		return Status{State: engine.AgentErrored, Message: msg}
	case c.failed != "":
		return Status{State: engine.AgentErrored, Message: readable(c.failed)}
	}

	return Status{State: engine.AgentCompleted}
}
