package agents_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uagent/core"

	"github.com/viktordanov/uah/internal/agents"
	"github.com/viktordanov/uah/internal/codereview"
	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/engine/embedded"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/testing/fakellm"
)

// askUser turns on request_user_input, as the TUI's session does.
func askUser(c *embedded.Config) { c.AskUser = true }

// ask is a child's request_user_input call with one question.
func ask(id, question string) fakellm.Reply {
	return fakellm.Reply{Calls: []fakellm.Call{call(engine.QuestionToolName,
		`{"questions":[{"id":"`+id+`","header":"Pick","question":"`+question+`","options":[{"label":"Keep","description":"k"},{"label":"Drop","description":"d"}]}]}`)}}
}

func (ev *events) questions() session.QuestionsAsked {
	ev.t.Helper()

	return ev.until("QuestionsAsked", func(x core.Event) bool { _, ok := x.(session.QuestionsAsked); return ok }).(session.QuestionsAsked)
}

func answer(label string) engine.Answers { return engine.Answers{"q": {Answers: []string{label}}} }

// TestQuestions_ChildAsksTheUser: with [questions] subagents on, a plain
// child is offered request_user_input; its call reaches the root session
// with the child's ID and nickname, stays open after the parent's run
// ends, and the answer goes to that child only.
func TestQuestions_ChildAsksTheUser(t *testing.T) {
	parentGate := make(chan struct{})
	e := newEnv(t, agents.Config{Questions: true},
		fakellm.Reply{Calls: []fakellm.Call{call("spawn_agent", `{"message":"CHILD-Q decide"}`)}},
		fakellm.Reply{Gate: parentGate, Text: "started it"},
	)
	e.llm.Route("CHILD-Q", ask("q", "Keep the file?"), fakellm.Reply{Text: "kept"})
	s, ev := e.open(t, true, askUser)

	_, err := s.Submit("delegate")
	require.NoError(t, err)
	q := ev.questions()
	close(parentGate)
	assert.Equal(t, "started it", ev.finished().Answer)
	ev.until("Idle", func(x core.Event) bool { _, ok := x.(session.Idle); return ok })

	assert.True(t, strings.HasPrefix(q.AgentID, session.SubagentIDPrefix), q.AgentID)
	assert.Equal(t, []string{"Ada"}, q.AgentPath)
	require.Len(t, q.Questions, 1)
	assert.Equal(t, "Keep the file?", q.Questions[0].Question)
	require.NoError(t, s.AnswerQuestions(q.ID, answer("Keep")), "the questions are still open while the parent is idle")
	assert.Equal(t, "Ada", ev.agentState(engine.AgentCompleted).Nickname)

	assert.Contains(t, childOutputs(e, "CHILD-Q"), `{"answers":{"q":{"answers":["Keep"]}}}`, "the child got the answer")
	assert.Contains(t, requestWith(t, e, "CHILD-Q").ToolNames, engine.QuestionToolName)
	for _, r := range e.llm.Requests() {
		if !isChild(r) {
			assert.NotContains(t, strings.Join(r.ToolOutputs, "\n"), `"answers"`, "the parent never sees the answer")
		}
	}
}

// TestQuestions_EscSkips: a skipped question gives the child "the user
// skipped the question"; it carries on, and the parent's run is not
// interrupted.
func TestQuestions_EscSkips(t *testing.T) {
	e := newEnv(t, agents.Config{Questions: true},
		fakellm.Reply{Calls: []fakellm.Call{call("spawn_agent", `{"message":"CHILD-S decide"}`)}},
		callWith("wait_agent", `{"targets":["ID"]}`),
		fakellm.Reply{Text: "done"},
	)
	e.llm.Route("CHILD-S", ask("q", "Keep the file?"), fakellm.Reply{Text: "carried on"})
	s, ev := e.open(t, true, askUser)

	_, err := s.Submit("delegate")
	require.NoError(t, err)
	q := ev.questions()
	require.NoError(t, s.SkipQuestions(q.ID))
	result := ev.finished()

	assert.Equal(t, core.StatusOK, result.Status)
	assert.Equal(t, "done", result.Answer)
	assert.Contains(t, childOutputs(e, "CHILD-S"), engine.QuestionSkipped)
	assert.Contains(t, answers(e), `{"completed":"carried on"}`, "the child was not interrupted")
	for _, x := range ev.all {
		if a, ok := x.(session.QuestionsAnswered); ok {
			assert.True(t, a.Skipped)
			assert.False(t, a.Canceled)
		}
	}
}

// TestQuestions_TwoChildrenAtOnce: two children ask at the same time; each
// set of questions names its child, and each answer reaches its own child.
func TestQuestions_TwoChildrenAtOnce(t *testing.T) {
	e := newEnv(t, agents.Config{Questions: true},
		fakellm.Reply{Calls: []fakellm.Call{
			call("spawn_agent", `{"message":"CHILD-ONE decide"}`),
			call("spawn_agent", `{"message":"CHILD-TWO decide"}`),
		}},
		fakellm.Reply{From: func(req fakellm.Request) fakellm.Reply {
			all := ids(req)
			return fakellm.Reply{Calls: []fakellm.Call{call("wait_agent", `{"targets":["`+all[0]+`","`+all[1]+`"]}`)}}
		}},
		fakellm.Reply{From: func(req fakellm.Request) fakellm.Reply {
			all := ids(req)
			return fakellm.Reply{Calls: []fakellm.Call{call("wait_agent", `{"targets":["`+all[0]+`","`+all[1]+`"]}`)}}
		}},
		fakellm.Reply{Text: "done"},
	)
	e.llm.Route("CHILD-ONE", ask("q", "One?"), fakellm.Reply{Text: "one done"})
	e.llm.Route("CHILD-TWO", ask("q", "Two?"), fakellm.Reply{Text: "two done"})
	s, ev := e.open(t, true, askUser)

	_, err := s.Submit("delegate twice")
	require.NoError(t, err)
	first, second := ev.questions(), ev.questions()

	assert.NotEqual(t, first.AgentID, second.AgentID)
	assert.ElementsMatch(t, []string{"Ada", "Babbage"}, []string{first.AgentPath[0], second.AgentPath[0]})
	for _, q := range []session.QuestionsAsked{second, first} {
		label := "Keep"
		if q.Questions[0].Question == "Two?" {
			label = "Drop"
		}
		require.NoError(t, s.AnswerQuestions(q.ID, answer(label)))
	}
	assert.Equal(t, "done", ev.finished().Answer)

	one, two := childOutputs(e, "CHILD-ONE"), childOutputs(e, "CHILD-TWO")
	assert.Contains(t, one, `["Keep"]`)
	assert.NotContains(t, one, `["Drop"]`)
	assert.Contains(t, two, `["Drop"]`)
	assert.NotContains(t, two, `["Keep"]`)
}

// TestQuestions_Nested: a subagent's subagent asks through both parents:
// the root gets the path from its own child down, and its child's ID, the
// agent the user can open; the answer goes back down; and interrupting the
// agent between them ends the question.
func TestQuestions_Nested(t *testing.T) {
	asked := make(chan engine.QuestionRequest, 1)
	root := func(ctx context.Context, req engine.QuestionRequest) (engine.Answers, error) {
		asked <- req
		if req.CallID == "wait" {
			<-ctx.Done()

			return nil, ctx.Err()
		}

		return answer("Keep"), nil
	}
	rex, interruptAda := agents.NestedQuestions(root)
	require.NotNil(t, rex)

	got, err := rex(context.Background(), engine.QuestionRequest{CallID: "call"})
	require.NoError(t, err)
	assert.Equal(t, answer("Keep"), got)
	req := <-asked
	assert.Equal(t, "ada-id", req.AgentID, "the root's own child, whose view the user can open")
	assert.Equal(t, []string{"Ada", "Rex"}, req.AgentPath)

	done := make(chan error, 1)
	go func() { _, err := rex(context.Background(), engine.QuestionRequest{CallID: "wait"}); done <- err }()
	<-asked
	interruptAda()
	select {
	case err := <-done:
		assert.True(t, errors.Is(err, context.Canceled), "%v", err)
	case <-time.After(waitTimeout):
		t.Fatal("interrupting Ada did not end Rex's question")
	}

	none, _ := agents.NestedQuestions(nil)
	assert.Nil(t, none, "no user at the root: no one on the path is offered the tool")
}

// TestQuestions_ExecRefuses: uah exec offers the tool to no agent, so a
// forked child's call is refused at once and a plain child does not get
// it, with [questions] subagents on.
func TestQuestions_ExecRefuses(t *testing.T) {
	e := newEnv(t, agents.Config{Questions: true},
		fakellm.Reply{Calls: []fakellm.Call{call("spawn_agent", `{"message":"CHILD-FORK go on","fork_context":true}`)}},
		callWith("wait_agent", `{"targets":["ID"]}`),
		fakellm.Reply{Calls: []fakellm.Call{call("spawn_agent", `{"message":"CHILD-PLAIN look"}`)}},
		callWithLast("wait_agent", `{"targets":["ID"]}`),
		fakellm.Reply{Text: "done"},
	)
	e.llm.Route("CHILD-FORK", ask("q", "Which?"), fakellm.Reply{Text: "asked"})
	e.llm.Route("CHILD-PLAIN", fakellm.Reply{Text: "plain"})
	s, ev := e.open(t, false) // as uah exec: not interactive, no question tool

	_, err := s.Submit("delegate")
	require.NoError(t, err)
	assert.Equal(t, "done", ev.finished().Answer)

	assert.NotContains(t, parentRequest(t, e, 0).ToolNames, engine.QuestionToolName)
	assert.NotContains(t, requestWith(t, e, "CHILD-PLAIN").ToolNames, engine.QuestionToolName)
	assert.Contains(t, childOutputs(e, "CHILD-FORK"), `tool "request_user_input" is not available in this session`)
	for _, x := range ev.all {
		_, asked := x.(session.QuestionsAsked)
		assert.False(t, asked, "no question reached the session")
	}
}

// TestQuestions_ChildWaitingIsNotStalled keeps a child whose questions are
// open, however long the user takes.
func TestQuestions_ChildWaitingIsNotStalled(t *testing.T) {
	e := newEnv(t, agents.Config{Questions: true, StallAfter: time.Second},
		fakellm.Reply{Calls: []fakellm.Call{call("spawn_agent", `{"message":"CHILD-W decide"}`)}},
		callWith("wait_agent", `{"targets":["ID"]}`),
		fakellm.Reply{Text: "done"},
	)
	e.llm.Route("CHILD-W", ask("q", "Keep?"), fakellm.Reply{Text: "decided"})
	s, ev := e.open(t, true, askUser)

	_, err := s.Submit("delegate")
	require.NoError(t, err)
	q := ev.questions()
	time.Sleep(3 * time.Second) // three times StallAfter
	require.NoError(t, s.AnswerQuestions(q.ID, answer("Keep")))
	assert.Equal(t, "done", ev.finished().Answer)
	assert.Contains(t, answers(e), `{"completed":"decided"}`)
}

// TestQuestions_ReviewerNeverAsks: /review's reviewer keeps its two tools
// with [questions] subagents on.
func TestQuestions_ReviewerNeverAsks(t *testing.T) {
	e := newEnv(t, agents.Config{Questions: true})
	e.llm.Route(uncommitted, fakellm.Reply{Text: reviewAnswer})
	s, ev := e.open(t, true, askUser)

	require.NoError(t, s.Review(context.Background(), codereview.Target{Kind: codereview.Uncommitted}))
	require.Empty(t, ev.reviewFinished().Err)

	reqs := reviewerRequests(e)
	require.NotEmpty(t, reqs)
	for _, r := range reqs {
		assert.Equal(t, []string{"Bash", "ViewImage"}, r.ToolNames)
	}
}
