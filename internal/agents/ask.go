package agents

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/engine"
)

// askFor asks a child's approvals through its parent's session, with the
// child's nickname in the justification. The prompt stays open after the
// parent's run ends; it ends when the child is interrupted or closed.
func (m *Manager) askFor(c *child) approval.Ask {
	return func(ctx context.Context, p approval.Prompt) approval.Answer {
		m.mu.Lock()
		ask := m.parents[c.parent].Ask
		asks := c.asks
		m.mu.Unlock()
		if ask == nil {
			return approval.DeclineBecause("no one can approve commands of agent " + c.nickname + " in this session")
		}
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		stop := context.AfterFunc(asks, cancel) //nolint:contextcheck // the child's interrupt or close also ends the prompt
		defer stop()
		p.Justification = strings.TrimSpace("agent " + c.nickname + ": " + p.Justification)
		m.asking(c, 1)
		defer m.asking(c, -1)

		return ask(ctx, p)
	}
}

// questionsFor asks a child's questions (request_user_input) through its
// parent's session, as askFor asks its approvals, or returns nil when
// subagents may not ask ([questions] subagents is off) or the parent's
// run has no user (uah exec), so the child is not offered the tool. Each
// level puts its child's nickname in front of the path and names its
// child as the agent, so the root session gets the path from its own
// child down to the one that asks, and its child's ID. The questions stay
// open after the parent's run ends; they end when the child is
// interrupted or closed. The child's stall clock stops meanwhile.
func (m *Manager) questionsFor(c *child, p engine.AgentParent) engine.AskUser {
	if !m.cfg.Questions || p.AskUser == nil {
		return nil
	}

	return func(ctx context.Context, req engine.QuestionRequest) (engine.Answers, error) {
		m.mu.Lock()
		ask := m.parents[c.parent].AskUser
		asks := c.asks
		m.mu.Unlock()
		if ask == nil {
			return nil, engine.ErrNoUser
		}
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		stop := context.AfterFunc(asks, cancel) //nolint:contextcheck // the child's interrupt or close also ends the questions
		defer stop()
		req.AgentID = c.id
		req.AgentPath = append([]string{c.nickname}, slices.Clone(req.AgentPath)...)
		m.asking(c, 1)
		defer m.asking(c, -1)

		return ask(ctx, req)
	}
}

// asking counts a child's open approval or questions in or out, and
// restarts its stall clock: the time the user takes is not the child's.
func (m *Manager) asking(c *child, n int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c.asking += n
	c.active = time.Now()
	if c.quiet != nil {
		c.quiet.Reset(m.cfg.StallAfter)
	}
}
