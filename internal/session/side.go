package session

import (
	"context"
	"errors"

	"github.com/viktordanov/uah/internal/engine"
)

// AskSide bypasses the session loop and its queue, hooks and recorders.
// The caller owns the exchange. Closing either owner cancels the call.
func (s *Session) AskSide(ctx context.Context, in engine.SideInput) (string, error) {
	r, ok := s.eng.(engine.SideResponder)
	if !ok {
		return "", errors.New("this engine has no side conversations")
	}
	if err := s.ctx.Err(); err != nil {
		return "", err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(s.ctx, cancel) //nolint:contextcheck // closing the session also closes its side panel
	defer stop()
	cfg := s.current.Load()

	return r.AnswerSide(ctx, cfg.Provider, cfg.BaseURL, cfg.Model, in)
}
