package session

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"

	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/codereview"
)

// ErrNoReview means the session's engine cannot run a reviewer.
var ErrNoReview = errors.New("/review needs the embedded engine")

// ReviewRequest is one review for a Reviewer to run: a fresh read-only
// session beside the parent, with Codex's rubric as its system prompt and
// Prompt as its only message.
type ReviewRequest struct {
	ParentID string
	// ReviewerID is the reviewer's session ID, a subagent's
	// (NewSubagentID); the main agent reaches the reviewer by it.
	ReviewerID string
	// Settings are the reviewer's, from ReviewSettings.
	Settings Settings
	Prompt   string
	// Activity gets the reviewer's tool events, its failed commands'
	// output, and its model responses as they happen.
	Activity func(core.Event)
}

// ReviewAnswer is the reviewer's answer and the tokens it used. Limit
// says which of the review's limits stopped it ("" for none), and
// Interrupted that the review was stopped from outside, such as by the
// main agent's close_agent.
type ReviewAnswer struct {
	Text        string
	Tokens      core.Tokens
	Limit       ReviewLimit
	Interrupted bool
}

// ReviewLimit is the limit that stopped a review: the reviewer was told
// to answer with what it had, and stopped after that turn.
type ReviewLimit string

// The review's limits.
const (
	ReviewTimeLimit  ReviewLimit = "time"
	ReviewTokenLimit ReviewLimit = "token"
)

// Reviewer runs reviews; internal/agents implements it. ReviewSettings
// are the reviewer's settings for a parent with these. Review returns the
// reviewer's answer, or an error when it failed or ctx ended, with the
// tokens it used either way.
type Reviewer interface {
	ReviewSettings(parent Settings) Settings
	Review(ctx context.Context, req ReviewRequest) (ReviewAnswer, error)
}

// ReviewStarted means a /review began: Hint says what it looks at,
// Model and Effort what the reviewer runs on, and ReviewerID is the
// reviewer's session.
type ReviewStarted struct {
	At         time.Time
	ID         string
	Hint       string
	Model      string
	Effort     string
	ReviewerID string
}

// ReviewActivity is one of the reviewer's tool events (core.ToolCalled,
// ToolStarted, ToolFinished, and the engine's ToolOutput, a failed
// command's output) or model responses (core.ModelResponded, for its
// tokens so far).
type ReviewActivity struct {
	At    time.Time
	ID    string
	Event core.Event
}

// ReviewFinished ends a review: its output, or Interrupted, or the error
// that stopped it (Err), the tokens the reviewer used, and the limit that
// stopped it, if one did (with its output, or with Err when the
// reviewer did not answer even then).
type ReviewFinished struct {
	At          time.Time
	ID          string
	Output      codereview.Output
	Interrupted bool
	Err         string
	Tokens      core.Tokens
	Limit       ReviewLimit
}

func (e ReviewStarted) OccurredAt() time.Time  { return e.At }
func (e ReviewActivity) OccurredAt() time.Time { return e.At }
func (e ReviewFinished) OccurredAt() time.Time { return e.At }

type cmdReview struct {
	hint     string
	reviewer Reviewer
	cancel   context.CancelFunc
}

// reviewStart is a started review: its ID, the reviewer's session ID,
// and the reviewer's settings.
type reviewStart struct {
	id, reviewer string
	settings     Settings
}

// Review runs Codex's /review of the target: a subagent with Codex's
// review rubric, read-only, reviews the changes and answers with findings.
// It returns when the review ends: when the reviewer answers, ctx ends, an
// interrupt stops it, or the session closes. The findings reach the main
// agent as Codex hands them over, in a <user_action> message that goes
// with the next message (as Inject does); an interrupted review sends
// Codex's interrupted form. One review runs at a time.
func (s *Session) Review(ctx context.Context, target codereview.Target) error {
	reviewer, ok := s.reviewer()
	if !ok {
		return ErrNoReview
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(s.ctx, cancel) //nolint:contextcheck // closing the session also stops the review
	defer stop()
	start, err := call[reviewStart](s, cmdReview{hint: target.Hint(), reviewer: reviewer, cancel: cancel})
	if err != nil {
		return err
	}
	fin := ReviewFinished{ID: start.id}
	scope, err := codereview.Prepare(ctx, start.settings.Workspace, target)
	var answer ReviewAnswer
	if err == nil {
		answer, err = reviewer.Review(ctx, ReviewRequest{
			ParentID: s.id, ReviewerID: start.reviewer, Settings: start.settings, Prompt: scope.Prompt,
			Activity: func(e core.Event) {
				s.post(evNotify{event: ReviewActivity{At: time.Now(), ID: start.id, Event: e}})
			},
		})
		fin.Tokens, fin.Limit = answer.Tokens, answer.Limit
	}
	switch {
	case ctx.Err() != nil, answer.Interrupted:
		fin.Interrupted, fin.Output = true, codereview.Output{}
	case err != nil:
		fin.Err = err.Error()
	default:
		fin.Output = scope.Assess(ctx, answer.Text)
		if answer.Limit != "" {
			fin.Output.Validity = codereview.Incomplete
			fin.Output.ValidityReason = "review stopped at the " + string(answer.Limit) + " limit"
		}
		if ctx.Err() != nil {
			fin.Interrupted, fin.Output = true, codereview.Output{}
		}
	}
	s.post(evDo(func() { s.onReviewDone(fin) }))

	return nil
}

// reviewRunningNote tells the main agent, in a run that starts while a
// /review runs, that the review is the user's: its reviewer is one of the
// agent's agents, which it leaves alone unless the user asks, and its
// findings come with a later message.
func reviewRunningNote(reviewerID string) string {
	return "A /review the user started is still running. Its reviewer is agent " + reviewerID + ", started by the user: " +
		"leave it alone unless the user asks you to act on it. If they do, reach it with the agent tools (send_input, wait_agent, close_agent), " +
		"never through uah's files. Its findings come to you with the user's next message after it ends; the user stops it with esc esc or /stop."
}

// reviewer is the engine's Reviewer, if it has one.
func (s *Session) reviewer() (Reviewer, bool) {
	e, ok := s.eng.(SubagentsEngine)
	if !ok {
		return nil, false
	}
	r, ok := e.Subagents().(Reviewer)

	return r, ok
}

// onReview starts a review unless one is running; the session's
// interrupt stops it.
func (s *Session) onReview(c cmdReview) (reviewStart, error) {
	if s.reviewStop != nil {
		return reviewStart{}, errors.New("a review is already running")
	}
	id := reportIDPrefix + uuid.NewString()
	s.reviewStop, s.reviewerID = c.cancel, NewSubagentID()
	settings := c.reviewer.ReviewSettings(s.settings)
	s.emit(ReviewStarted{At: time.Now(), ID: id, Hint: c.hint, Model: settings.Model, Effort: settings.Effort, ReviewerID: s.reviewerID})

	return reviewStart{id: id, reviewer: s.reviewerID, settings: settings}, nil
}

// onReviewDone reports the review and holds Codex's exit message for the
// next run. A failed review sends nothing: Codex's thread gets no review
// then either.
func (s *Session) onReviewDone(fin ReviewFinished) {
	s.reviewStop, s.reviewerID = nil, ""
	fin.At = time.Now()
	s.emit(fin)
	if s.state != StateClosed && fin.Err == "" {
		s.held = append(s.held, core.UserInput{ID: fin.ID, Text: codereview.ExitMessage(fin.Output, fin.Interrupted)})
	}
}

// stopReview stops a running review (an interrupt).
func (s *Session) stopReview() {
	if s.reviewStop != nil {
		s.reviewStop()
	}
}
