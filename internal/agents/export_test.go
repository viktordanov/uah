package agents

import (
	"context"
	"encoding/json"
	"time"

	"github.com/viktordanov/uah/internal/contextusage"
	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/session"
)

// BeforeSubmit runs f before each message goes to a child's session.
func (m *Manager) BeforeSubmit(f func(message string)) { m.beforeSubmit = f }

// AfterSteer runs f once a steer of a child's queue settled.
func (m *Manager) AfterSteer(f func()) { m.afterSteer = f }

// WaitResult is wait_agent's result for the statuses, as JSON.
func WaitResult(statuses map[string]Status, timedOut bool) string {
	data, _ := json.Marshal(newWaitResult(statuses, timedOut))

	return string(data)
}

// A direct test wait accepts the result synchronously.
func (m *Manager) wait(ctx context.Context, parentID string, ids []string, timeout time.Duration) (waitResult, error) {
	res, err := m.prepareWait(ctx, parentID, ids, timeout)
	m.finishWait(res.pending, err == nil)
	res.pending = nil
	return res, err
}

// Wait is wait_agent without its one-minute minimum, for tests.
func (m *Manager) Wait(ctx context.Context, parentID string, ids []string, timeout time.Duration) (map[string]Status, bool, error) {
	res, err := m.wait(ctx, parentID, ids, timeout)

	return res.Status, res.TimedOut, err
}

// ChildOptions are the session options a default child of the parent's
// latest run would open with.
func (m *Manager) ChildOptions(parentID string) session.Options {
	m.mu.Lock()
	defer m.mu.Unlock()

	return m.childOptions(m.parents[parentID], newChild("child-id", parentID, "", "Ada"), Role{}, record{}, nil)
}

// ContextUsage is /context for a child of this process.
func (m *Manager) ContextUsage(id string) (contextusage.Usage, bool) {
	m.mu.Lock()
	c, ok := m.children[id]
	m.mu.Unlock()
	if !ok || c.s == nil {
		return contextusage.Usage{}, false
	}

	return c.s.ContextUsage()
}

// Waiting reports how many wait_agent calls of the parent are pending on
// the child.
func (m *Manager) Waiting(parentID, id string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	if c, ok := m.find(parentID, id); ok {
		return c.waiters
	}

	return 0
}

// ForkDepthNote is what a fork at the depth limit is told before its task.
const ForkDepthNote = forkDepthNote

// NestedQuestions is how Rex asks the user, Rex being the subagent of Ada,
// the root session's subagent, with ask as the root's asker: the chain the
// runs of Ada's and Rex's sessions would attach, which MaxDepth keeps from
// being spawned. interruptAda interrupts Ada.
func NestedQuestions(ask engine.AskUser) (rex engine.AskUser, interruptAda func()) {
	m := New(Config{MaxDepth: 1, Questions: true})
	ada, r := newChild("ada-id", "root-id", "", "Ada"), newChild("rex-id", "ada-id", "", "Rex")
	m.parents["root-id"] = engine.AgentParent{SessionID: "root-id", AskUser: ask}
	m.parents["ada-id"] = engine.AgentParent{SessionID: "ada-id", AskUser: m.questionsFor(ada, m.parents["root-id"])}
	interrupt := func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		ada.cancelAsks()
	}

	return m.questionsFor(r, m.parents["ada-id"]), interrupt
}

// CheckStallWhileAsking evaluates the watcher's decision on the real
// child at the question or approval barrier. Hold the lock throughout
// and supply elapsed time without touching the timer or activity clock.
func (m *Manager) CheckStallWhileAsking() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, c := range m.children {
		if c.asking > 0 && c.status.State == engine.AgentRunning && c.s != nil {
			after := m.cfg.StallAfter

			return !c.closed && !c.review && len(c.waits) == 0 && c.stopCheck == 0 &&
				c.stallDelay(3*after, after) == after
		}
	}

	return false
}
