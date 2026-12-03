package session

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/viktordanov/uah/internal/engine"
)

// QuestionsAsked shows the agent's questions (request_user_input) to the
// user. The session waits for AnswerQuestions with its ID; the agent waits
// with it, with no time limit.
type QuestionsAsked struct {
	At time.Time
	ID string
	// CallID is the request_user_input call's ID.
	CallID    string
	Questions []engine.Question
	// AgentID and AgentPath name a subagent that asks
	// (engine.QuestionRequest): "" and nil for the session's own agent.
	AgentID   string
	AgentPath []string
}

// QuestionsAnswered ends the questions: the user answered, Skipped a
// subagent's questions (SkipQuestions), or Canceled by an interrupt, the
// run's end, or Close.
type QuestionsAnswered struct {
	At       time.Time
	ID       string
	Answers  engine.Answers
	Skipped  bool
	Canceled bool
}

func (e QuestionsAsked) OccurredAt() time.Time    { return e.At }
func (e QuestionsAnswered) OccurredAt() time.Time { return e.At }

// Loop messages for questions.
type (
	cmdQuestions struct {
		id      string
		req     engine.QuestionRequest
		reply   chan questionReply
		anytime bool
	}
	// cmdQuestionsGone withdraws questions whose ask ended.
	cmdQuestionsGone struct{ id string }
	cmdAnswer        struct {
		id      string
		answers engine.Answers
		// skip skips a subagent's questions.
		skip bool
	}
)

// questionReply is how pending questions end: answered, or skipped; a
// closed channel cancels them.
type questionReply struct {
	answers engine.Answers
	skipped bool
}

// openQuestions are pending questions: where their answers go, whether
// they may outlive the run (a subagent's, Options.AskUser), and whether a
// subagent asks them, so they may be skipped.
type openQuestions struct {
	reply    chan questionReply
	anytime  bool
	subagent bool
}

// AnswerQuestions answers pending questions.
func (s *Session) AnswerQuestions(id string, answers engine.Answers) error {
	_, err := call[struct{}](s, cmdAnswer{id: id, answers: answers})

	return err
}

// SkipQuestions skips a subagent's pending questions: the subagent gets
// engine.QuestionSkipped as the answer and continues. The session's own
// agent's questions cannot be skipped; an interrupt cancels them.
func (s *Session) SkipQuestions(id string) error {
	_, err := call[struct{}](s, cmdAnswer{id: id, skip: true})

	return err
}

// askUserFunc is how runs ask the user the agent's questions: Options.AskUser
// when set (a subagent asks through its parent); else through the session's
// events when the session is interactive and not a subagent's, whose own
// events no one answers; else nil. With anytime, the questions may stay open
// after the run ends.
func (s *Session) askUserFunc(anytime bool) engine.AskUser {
	switch {
	case s.askUserOverride != nil:
		return s.askUserOverride
	case !s.interactive || s.subagent:
		return nil
	}

	return func(ctx context.Context, req engine.QuestionRequest) (engine.Answers, error) {
		return s.askUser(ctx, req, anytime)
	}
}

// askUser runs on the engine's goroutine: it hands the questions to the
// loop and waits for the answers, or for ctx or the session to end.
func (s *Session) askUser(ctx context.Context, req engine.QuestionRequest, anytime bool) (engine.Answers, error) {
	id := uuid.NewString()
	reply := make(chan questionReply, 1)
	select {
	case s.in <- cmdQuestions{id: id, req: req, reply: reply, anytime: anytime}:
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-s.done:
		return nil, ErrClosed
	}
	select {
	case r, ok := <-reply:
		switch {
		case !ok:
			return nil, context.Canceled
		case r.skipped:
			return nil, engine.ErrQuestionsSkipped
		}

		return r.answers, nil
	case <-ctx.Done():
		s.post(cmdQuestionsGone{id: id})

		return nil, ctx.Err()
	case <-s.done:
		return nil, ErrClosed
	}
}

// onQuestions records pending questions and shows them, or cancels them at
// once while the session is closing, or, for a run's questions, while no
// run is live.
func (s *Session) onQuestions(c cmdQuestions) {
	live := s.state == StateRunning || (s.state == StateStarting && !s.interruptWhenStarted)
	if s.closeReply != nil || (!live && !c.anytime) {
		close(c.reply)

		return
	}
	s.questions[c.id] = openQuestions{reply: c.reply, anytime: c.anytime, subagent: c.req.AgentID != ""}
	s.emit(QuestionsAsked{
		At: time.Now(), ID: c.id, CallID: c.req.CallID, Questions: c.req.Questions,
		AgentID: c.req.AgentID, AgentPath: c.req.AgentPath,
	})
}

// onAnswer answers or skips pending questions.
func (s *Session) onAnswer(c cmdAnswer) error {
	q, ok := s.questions[c.id]
	switch {
	case !ok:
		return fmt.Errorf("no pending questions %q", c.id)
	case c.skip && !q.subagent:
		return fmt.Errorf("questions %q are the agent's own: interrupt to cancel them", c.id)
	}
	delete(s.questions, c.id)
	q.reply <- questionReply{answers: c.answers, skipped: c.skip}
	s.emit(QuestionsAnswered{At: time.Now(), ID: c.id, Answers: c.answers, Skipped: c.skip})

	return nil
}

// cancelQuestions cancels the pending questions, so a waiting run can stop:
// all of them, or only the run's, which end with it.
func (s *Session) cancelQuestions(all bool) {
	for id, q := range s.questions {
		if all || !q.anytime {
			s.dropQuestions(id)
		}
	}
}

// dropQuestions cancels one set of pending questions.
func (s *Session) dropQuestions(id string) {
	q, ok := s.questions[id]
	if !ok {
		return
	}
	delete(s.questions, id)
	close(q.reply)
	s.emit(QuestionsAnswered{At: time.Now(), ID: id, Canceled: true})
}
