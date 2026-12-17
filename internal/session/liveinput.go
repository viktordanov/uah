package session

import (
	"context"
	"slices"
	"sync"

	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/engine"
)

// Live preparation reads the checkout and instruction files, and a clear
// can run module checks. Only the worker does that work. The session loop
// owns the queue and submits each completed batch before starting the next.
type liveInputs struct {
	pending []*liveInput
	cancel  context.CancelFunc
	workers sync.WaitGroup
}

type liveInput struct {
	input   *core.UserInput // nil for a clear
	clearID string
	reply   func()
}

// The TUI sends commands serially, so it needs an immediate reply to
// send an interrupt or approval next. For noninteractive callers keep
// the delivery boundary. Withdrawing any job, even the last one queued,
// completes only that job. All callbacks run on the session loop.
func (s *Session) handleRequest(r request) {
	before := len(s.preparing.pending)
	value, err := s.handle(r.cmd)
	result := reply{value: value, err: err}
	if pending := s.preparing.pending; !s.interactive && len(pending) > before {
		left := len(pending) - before
		complete := func() {
			left--
			if left == 0 {
				r.reply <- result
			}
		}
		for _, job := range pending[before:] {
			job.reply = complete
		}

		return
	}
	r.reply <- result
}

func (s *Session) sendSteer(input core.UserInput) bool {
	if s.prepareLive(&input) {
		return true
	}
	if err := s.run.Send(input); err != nil {
		return false
	}
	s.steerSent(input)

	return true
}

func (s *Session) steerSent(input core.UserInput) {
	s.markSent([]core.UserInput{input})
	s.live = append(s.live, input)
}

// prepareLive reports whether this run handles preparation off the loop.
func (s *Session) prepareLive(input *core.UserInput) bool {
	run, ok := s.run.(engine.LivePreparer)
	if !ok {
		return false
	}
	job := &liveInput{input: input}
	if input == nil {
		job.clearID = s.clearID
		run.ReserveClear() // before a tool result can start another request
	}
	p := &s.preparing
	p.pending = append(p.pending, job)
	if len(p.pending) == 1 {
		s.prepareNext(s.ctx, run)
	}

	return true
}

func (s *Session) prepareNext(parent context.Context, run engine.LivePreparer) {
	p := &s.preparing
	job := p.pending[0]
	ctx, cancel := context.WithCancel(parent)
	p.cancel = cancel
	p.workers.Go(func() {
		deliver := run.PrepareLive(ctx, job.input, job.clearID)
		s.post(evDo(func() { s.finishPreparation(run, job, deliver) }))
	})
}

func (s *Session) finishPreparation(run engine.LivePreparer, job *liveInput, deliver func() error) {
	p := &s.preparing
	if len(p.pending) == 0 || p.pending[0] != job {
		return // this run ended or was interrupted
	}
	if err := deliver(); err != nil {
		// Restart with any pending input. A failed baseline must also
		// release the request waiting on this run's clear.
		s.restartAfterStop = true
		s.interruptLive()

		return
	}
	p.cancel()
	p.cancel = nil
	p.pending[0] = nil
	p.pending = p.pending[1:]
	if job.input != nil {
		s.steerSent(*job.input)
	} else {
		s.clearPending = true // until the engine confirms the clear
	}
	if job.reply != nil {
		job.reply()
	}
	if len(p.pending) > 0 {
		s.prepareNext(s.ctx, run)
	}
}

// Removing the job first invalidates even a completion already posted
// to the loop. A blocked read may outlive its context, so advance without
// waiting for the canceled worker to return.
func (s *Session) withdrawPreparing(id string) bool {
	p := &s.preparing
	i := slices.IndexFunc(p.pending, func(job *liveInput) bool {
		return job.input != nil && job.input.ID == id
	})
	if i < 0 {
		return false
	}
	run, ok := s.run.(engine.LivePreparer)
	if !ok {
		return false
	}
	job := p.pending[i]
	p.pending = slices.Delete(p.pending, i, i+1)
	run.WithdrawAfterTool(id)
	if i == 0 {
		p.cancel()
		p.cancel = nil
		if len(p.pending) > 0 {
			s.prepareNext(s.ctx, run)
		}
	}
	if job.reply != nil {
		job.reply()
	}

	return true
}

// As with unread live input, pending steers go before ordinary queued
// messages. A clear the run did not start applies to the next run.
func (s *Session) cancelPreparations() {
	p := &s.preparing
	if p.cancel == nil {
		return
	}
	p.cancel()
	p.cancel = nil
	var unsent []core.UserInput
	for _, job := range p.pending {
		if job.input != nil {
			unsent = append(unsent, *job.input)
		} else {
			s.clearPending = true
		}
	}
	s.queue = slices.Concat(unsent, s.queue)
	for _, job := range p.pending {
		if job.reply != nil {
			job.reply()
		}
	}
	p.pending = nil
}
