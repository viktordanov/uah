package agents

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/instructions"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/internal/sessionfile"
)

// Codex's refusals for spawn_agent.
var (
	errDepth    = errors.New("Agent depth limit reached. Solve the task yourself.")                                                              //nolint:staticcheck // Codex's message, word for word
	errForkType = errors.New("Full-history forked agents inherit the parent agent type; omit agent_type, or spawn without a full-history fork.") //nolint:staticcheck // as above
	// errPersistentChild refuses persistent mode, which only the root
	// session runs (docs/design/persistent-mode.md).
	errPersistentChild = errors.New(`invalid effort "persistent": subagents do not run persistent mode; omit reasoning_effort or pick a level`)
	// errNoAgents refuses the other agent tools at the depth limit.
	errNoAgents = errors.New("Agent depth limit reached: this agent cannot start agents, so it has none to message, wait for, or close. Do not call the agent tools again. Solve the task yourself.") //nolint:staticcheck // as errDepth
)

// spawn starts a child with its first message and returns at once. With
// fork_context, the child starts from a copy of the parent's history.
func (m *Manager) spawn(ctx context.Context, call engine.AgentCall, a spawnArgs) (spawnResult, error) {
	parentID := call.ParentID
	if err := m.checkDepth(parentID); err != nil {
		return spawnResult{}, err
	}
	if err := m.checkModel(ctx, a.Model, a.ForkContext); err != nil {
		return spawnResult{}, err
	}
	role, rec, err := m.spawnRole(parentID, a)
	if err != nil {
		return spawnResult{}, err
	}
	rec.CallID, rec.Task = call.CallID, a.Message
	c, err := m.start(parentID, session.NewSubagentID(), role, rec, nil) //nolint:contextcheck // children outlive the call that started them
	if err != nil {
		return spawnResult{}, err
	}
	if a.ForkContext {
		if err := m.fork(ctx, c, call); err != nil {
			m.discard(c)

			return spawnResult{}, err
		}
	}
	m.startHooks(ctx, c)
	message := a.Message
	if note := m.firstNote(c); note != "" {
		message += "\n\n" + note
	}
	if _, err := m.submitWithContext(c, message, len(a.Message), session.SendAfterRun); err != nil {
		m.discard(c)

		return spawnResult{}, err
	}
	if ctx.Err() != nil { // the parent's run stopped meanwhile
		m.closeTree(c)

		return spawnResult{}, fmt.Errorf("the spawn stopped: %w", ctx.Err())
	}

	return spawnResult{AgentID: c.id, Nickname: c.nickname}, nil
}

// depthNote tells a child at the depth limit what errDepth and errNoAgents
// would: it has the agent tools only for its parent's prompt cache.
const depthNote = "You are a subagent at the agent depth limit: spawn_agent, send_input, wait_agent, close_agent and resume_agent fail here. Solve the task yourself."

// firstNote ends a new child's first message, so its system prompt and prefix stay its parent's
// (one message: the runner may ask the model as soon as the first of two arrives).
// Codex's SubagentNote comes last; a fork keeps its parent's
// conversation, so it gets none.
func (m *Manager) firstNote(c *child) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var notes []string
	if m.depth(c.id) >= m.cfg.MaxDepth {
		notes = append(notes, depthNote)
	}
	if !c.forked {
		notes = append(notes, instructions.SubagentNote)
	}

	return strings.Join(notes, "\n\n")
}

// hasNote reports whether a child's messages carry its note. A child
// spawned while the note was in the system prompt has it in none, and its
// next message gets it (noteDue). An unreadable file counts as having it.
func hasNote(dir, id string) bool {
	found, err := sessionfile.Contains(filepath.Join(dir, id+".session.jsonl"), func(it sessionfile.Item) bool {
		var in sessionfile.Input
		if it.Kind != sessionfile.KindInput || it.Decode(&in) != nil || in.Kind != sessionfile.InputExternal {
			return false
		}
		text, err := in.Text()

		return err == nil && strings.Contains(text, instructions.SubagentNote)
	})

	return err != nil || found
}

// spawnRole is the new child's role and record. A fork keeps the parent's
// agent type, as in Codex, and none of its settings: the parent's history
// and system prompt already carry them.
func (m *Manager) spawnRole(parentID string, a spawnArgs) (Role, record, error) {
	rec := record{Model: a.Model, Effort: a.Effort, Fork: a.ForkContext}
	if a.Effort == session.EffortPersistent {
		return Role{}, rec, errPersistentChild
	}
	if !a.ForkContext {
		role, err := m.role(a.AgentType)
		rec.Role = role.Name

		return role, rec, err
	}
	if a.AgentType != "" {
		return Role{}, rec, errForkType
	}
	m.mu.Lock()
	inherited := ""
	if p, ok := m.children[parentID]; ok {
		inherited = p.role
	}
	m.mu.Unlock()
	role, err := m.role(inherited)
	if err != nil {
		role = Role{Name: inherited}
	}
	rec.Role = role.Name

	return role, rec, nil
}

// checkDepth refuses a spawn or resume from a session at the depth limit.
// Such a session is offered the tools only when it was forked, so its
// tools match its parent's.
func (m *Manager) checkDepth(parentID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.depth(parentID)+1 > m.cfg.MaxDepth {
		return errDepth
	}

	return nil
}

// atLimit reports whether a session is a child at the depth limit, which
// has the agent tools only for its parent's prompt cache (Attach).
func (m *Manager) atLimit(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()

	return m.cfg.MaxDepth > 0 && m.depth(id) >= m.cfg.MaxDepth
}

// forker is the engine's Forker, if it has one.
func (m *Manager) forker() (engine.Forker, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if ce, ok := m.eng.(childEngine); ok {
		f, ok := ce.Engine.(engine.Forker)

		return f, ok
	}

	return nil, false
}

// fork copies the parent's history, as it was when the model made the
// spawn call, into the child's new session.
func (m *Manager) fork(ctx context.Context, c *child, call engine.AgentCall) error {
	f, ok := m.forker()
	switch {
	case !ok:
		return errors.New("fork_context is not available on this engine")
	case call.CallID == "":
		return errors.New("fork_context needs the spawn call's ID")
	}
	if err := f.Fork(ctx, call.ParentID, c.id, call.CallID); err != nil {
		return fmt.Errorf("failed to fork the context: %w", err)
	}

	return nil
}

// start registers a child within the limit, opens its session, and
// watches it. A resumed child (resumed, its sidecar) opens its earlier
// session, with the settings it saved.
func (m *Manager) start(parentID, id string, role Role, rec record, resumed *session.Sidecar) (*child, error) {
	m.mu.Lock()
	parent, ok := m.parents[parentID]
	if !ok || m.eng == nil {
		m.mu.Unlock()

		return nil, errors.New("subagents are not available in this session")
	}
	if old, ok := m.children[id]; ok && !old.closed { // resumed twice at once
		m.mu.Unlock()

		return old, nil
	}
	if open := m.openIn(m.treeRoot(parentID)); open >= m.cfg.MaxThreads {
		m.mu.Unlock()

		return nil, fmt.Errorf("agent limit reached: %d agents are open; close one with close_agent first", open)
	}
	c := newChild(id, parentID, role.Name, m.nickname(parentID, role, rec.Nickname))
	c.forked, c.callID, c.task = rec.Fork, rec.CallID, rec.Task
	var saved *session.Saved
	if resumed != nil {
		c.status = Status{State: engine.AgentPendingInit}
		saved = cmp.Or(resumed.Settings, &session.Saved{})
	}
	m.children[id] = c
	eng, opts, key := m.eng, m.childOptions(parent, c, role, rec, saved), m.treeRoot(parentID)
	c.model, c.effort = opts.Settings.Model, opts.Settings.Effort
	m.mu.Unlock()
	if f, ok := m.forker(); ok {
		f.SetCacheKey(id, key) // as Codex keys every agent by its tree's session
	}
	m.scope(id, role, rec)

	// Children outlive the call that started them; Close stops them.
	s, err := session.Open(context.Background(), eng, opts) // children outlive the spawning call
	if err != nil {
		m.mu.Lock()
		delete(m.children, id)
		m.mu.Unlock()

		return nil, fmt.Errorf("failed to start the agent: %w", err)
	}
	if !m.adopt(c, s) {
		_ = s.Close()

		return nil, errors.New("the agent was closed before it started")
	}
	rec.Nickname = c.nickname
	_ = writeRecord(opts.SessionsDir, id, rec) // only resume_agent's nickname and role depend on it
	go m.watch(c)
	m.notify(c)

	return c, nil
}

// adopt gives a child its session unless it was closed meanwhile.
func (m *Manager) adopt(c *child, s *session.Session) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if c.closed {
		return false
	}
	c.s = s

	return true
}

// find returns the parent's child by ID, closed or not. It holds m.mu.
func (m *Manager) find(parentID, id string) (*child, bool) {
	c, ok := m.children[id]
	if !ok || c.parent != parentID || c.s == nil {
		return nil, false
	}

	return c, true
}

// notFound says a child is unknown, and how to reach one from an earlier
// process; a /review's reviewer is never one.
func (m *Manager) notFound(parentID, id string) error {
	sc, found, err := session.ReadSidecar(m.template().SessionsDir, id)
	switch {
	case id == "" || err != nil || !found:
	case m.isReview(id, sc):
		return errReviewer(id)
	case sc.Parent == parentID:
		return fmt.Errorf("agent with id %s is not loaded; resume it with resume_agent first", id)
	}

	return fmt.Errorf("agent with id %s not found", id)
}

// isReview reports whether a session is a /review's reviewer: one this
// process started, or one whose sidecar says so.
func (m *Manager) isReview(id string, sc session.Sidecar) bool {
	m.mu.Lock()
	defer m.mu.Unlock()

	return sc.Review || m.reviews[id]
}

// errReviewer refuses to resume a /review's reviewer whose review is not
// running here: a reviewer is reached as a live agent while its review
// runs, and its findings reached the agent when it ended.
func errReviewer(id string) error {
	return fmt.Errorf("agent with id %s is the reviewer of a /review the user started, which is not running here: it cannot be resumed. "+
		"Its findings came to you with the user's message after it ended", id)
}

// send gives a child another message; with interrupt, it stops the
// child's live run and handles the message at once.
func (m *Manager) send(parentID, id, message string, interrupt bool) (string, error) {
	m.mu.Lock()
	c, ok := m.find(parentID, id)
	closed := ok && (c.closed || c.ending)
	if ok && interrupt {
		c.cancelAsks()
		// The watchdog has already requested this interruption.
		interrupt = c.stopping == nil
	}
	if ok {
		c.stopStreak = 0
	}
	reserved := ok && !closed && c.review
	if reserved { // before the interrupt: its idle session must not end the review first
		c.reserved++
	}
	m.mu.Unlock()
	if reserved {
		defer func() {
			m.mu.Lock()
			c.reserved--
			m.mu.Unlock()
			select {
			case c.released <- struct{}{}:
			default: // one wake is enough: the review reads the rest
			}
		}()
	}
	switch {
	case !ok:
		return "", m.notFound(parentID, id)
	case closed:
		return "", fmt.Errorf("agent with id %s is closed", id)
	}
	when := session.SendAfterRun
	if c.review {
		// The review ends with its run, so a message after it would
		// never arrive: it goes into the live run.
		when = session.SendNow
	}
	if interrupt {
		if err := c.s.Interrupt(); err != nil {
			return "", fmt.Errorf("failed to interrupt the agent: %w", err)
		}
		when = session.SendNow
	}

	return m.submit(c, message, when)
}

// prepareWait returns when any of the children reaches a final status, with every
// final one's status, or when the timeout passes. An unknown child is
// final as not_found.
func (m *Manager) prepareWait(ctx context.Context, parentID string, ids []string, timeout time.Duration) (waitResult, error) {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	// The same children are counted down as up, even if resume_agent
	// replaces one meanwhile.
	var watched []*child
	m.mu.Lock()
	for _, id := range ids {
		if c, ok := m.find(parentID, id); ok {
			c.waiters++
			watched = append(watched, c)
		}
	}
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		for _, c := range watched {
			m.leaveWait(c)
		}
		m.mu.Unlock()
	}()
	for {
		m.mu.Lock()
		statuses, deliveries := m.finalStatuses(parentID, ids)
		changed := m.changed
		m.mu.Unlock()
		if len(statuses) > 0 {
			return m.fitWait(ctx, statuses, deliveries)
		}
		if err := ctx.Err(); err != nil {
			return waitResult{}, fmt.Errorf("the wait stopped: %w", err)
		}
		select {
		case <-changed:
		case <-timer.C:
			return newWaitResult(map[string]Status{}, true), nil
		case <-ctx.Done():
			return waitResult{}, fmt.Errorf("the wait stopped: %w", ctx.Err())
		}
	}
}

// Snapshot each final generation once under m.mu. Reserve even a batch
// that might not fit so a concurrent wake cannot lose the previous
// notification or deliver it twice while the wait is encoding.
func (m *Manager) finalStatuses(parentID string, ids []string) (map[string]Status, map[string]*waitDelivery) {
	deliveries := map[string]*waitDelivery{}
	out := map[string]Status{}
	for _, id := range ids {
		if _, seen := out[id]; seen {
			continue
		}
		c, ok := m.find(parentID, id)
		switch {
		case !ok:
			out[id] = Status{State: engine.AgentNotFound}
		case c.status.Final() && c.noting == c.gen && c.noting > 0:
			// The next change says whether the note reached the live run.
		case c.status.Final():
			out[id] = c.reported()
			if d := c.reserveDelivery(); d != nil {
				deliveries[id] = d
			}
		}
	}

	return out, deliveries
}

// Encode without m.mu. Return omitted generations immediately and let
// the coordinator settle only complete results. finishWait checks the
// frozen child and generation, even after a replacement or a wake.
func (m *Manager) fitWait(ctx context.Context, statuses map[string]Status, deliveries map[string]*waitDelivery) (waitResult, error) {
	var result waitResult
	if ctx.Err() == nil {
		result = newWaitResult(statuses, false)
	}
	err := ctx.Err()
	var dropped []*waitDelivery
	for id, d := range deliveries {
		if status, ok := result.Status[id]; err == nil && ok && len(status.outcomes) == len(result.Facts[id]) {
			result.pending = append(result.pending, d)
		} else {
			dropped = append(dropped, d)
		}
	}
	if len(dropped) > 0 {
		m.finishWait(dropped, false)
	}
	if err != nil {
		return waitResult{}, fmt.Errorf("the wait stopped: %w", err)
	}

	return result, nil
}

// closeAgent closes a child and its descendants and returns its status
// before it closed.
func (m *Manager) closeAgent(parentID, id string) (closeResult, error) {
	m.mu.Lock()
	c, ok := m.find(parentID, id)
	var result closeResult
	if ok {
		result.PreviousStatus = c.status
	}
	m.mu.Unlock()
	if !ok {
		return closeResult{}, m.notFound(parentID, id)
	}
	if c.review {
		m.stopReviewer(c) // the review ends as interrupted and closes it
		return result, nil
	}
	drains := make(map[string]chan []compaction.Outcome)
	m.stopTree(c, drains)
	// Session.Close ends the stream. Its watcher may still be folding
	// the last buffered events. Never wait for it under the manager lock.
	for id, done := range drains {
		if facts := <-done; len(facts) != 0 {
			if result.Facts == nil {
				result.Facts = make(map[string][]compaction.Outcome)
			}
			result.Facts[id] = facts
		}
	}

	return result, nil
}

func (m *Manager) closeTree(c *child) { m.stopTree(c, nil) }

// stopTree shuts down the child and its open descendants. Only an
// explicit close asks for their unreported terminal operations.
func (m *Manager) stopTree(c *child, drains map[string]chan []compaction.Outcome) {
	m.mu.Lock()
	if c.closed || m.children[c.id] != c {
		m.mu.Unlock()
		return
	}
	tree := m.subtree(c)
	for _, k := range tree {
		m.flushNote(k)
		if drains != nil && k.s != nil && !k.review {
			k.drain = make(chan []compaction.Outcome, 1)
			drains[k.id] = k.drain
		}
		k.closed = true
		k.releaseStall()
		k.cancelAsks()
	}
	m.mu.Unlock()
	for _, k := range tree {
		if s := k.session(m); s != nil {
			_ = s.Close()
		}
	}
}

// discard removes the sidecar, agent record and new lease of a child
// that never ran so it stays out of resume and disk usage reports.
func (m *Manager) discard(c *child) {
	m.closeTree(c)
	if s := c.session(m); s != nil {
		s.DiscardSubagentLease()
	}
	dir := m.template().SessionsDir
	_ = session.RemoveSidecar(dir, c.id)
	_ = os.Remove(recordPath(dir, c.id))
	m.mu.Lock()
	delete(m.children, c.id)
	m.mu.Unlock()
}

// resume opens a closed child again, or one from an earlier process, as
// long as its sidecar names this parent; an open child reports its status.
func (m *Manager) resume(_ context.Context, parentID, id string) (Status, error) {
	if err := m.checkDepth(parentID); err != nil {
		return Status{State: engine.AgentNotFound}, err
	}
	m.mu.Lock()
	c, ok := m.children[id]
	if ok && c.parent == parentID && !c.closed {
		status := c.status
		m.mu.Unlock()

		return status, nil
	}
	m.mu.Unlock()
	dir := m.template().SessionsDir
	sc, found, err := session.ReadSidecar(dir, id)
	switch {
	case id == "" || err != nil || !found || sc.Source != session.SourceSubagent || sc.Parent != parentID:
		return Status{State: engine.AgentNotFound}, fmt.Errorf("agent with id %s not found", id)
	case m.isReview(id, sc):
		return Status{State: engine.AgentNotFound}, errReviewer(id)
	case session.InUse(dir, id):
		// Nothing starts: a second run of it would fail to start.
		return Status{State: engine.AgentNotFound}, fmt.Errorf("agent with id %s is in use by another run, so it cannot be resumed now", id)
	}
	rec, _ := readRecord(dir, id)
	role, err := m.role(rec.Role)
	if err != nil {
		role = Role{} // the role file is gone: the default agent with the child's model
	}
	due := !rec.Fork && !hasNote(dir, id)
	c, err = m.start(parentID, id, role, rec, &sc) //nolint:contextcheck // children outlive the call that started them
	if err != nil {
		return Status{State: engine.AgentNotFound}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if due && c.gen == 0 {
		c.noteDue = instructions.SubagentNote
	}

	return c.status, nil
}
