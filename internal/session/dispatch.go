package session

import (
	"slices"
	"time"

	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/hooks"
)

// onSubmit accepts a message and sends it through its UserPromptSubmit hooks,
// or dispatches it directly when there are none to wait for.
func (s *Session) onSubmit(c cmdSubmit) core.UserInput {
	checking := s.hooks.jobs != nil && (s.hooks.runner.Has(hooks.UserPromptSubmit, "") || s.hooks.runner.Has(hooks.SessionStart, ""))
	input := core.UserInput{ID: inputID(c.text, c.userBytes, checking), Text: c.text}
	if c.authored >= 0 {
		input.Origin = UserOrigin(c.text, c.authored, checking)
	}
	s.afterTool[input.ID] = c.when == SendAfterTool
	s.emit(InputQueued{At: time.Now(), Input: input, AfterTool: s.afterTool[input.ID]})
	s.hooks.stopStreak = 0
	s.hooks.stopGen++ // a pending Stop hook no longer decides anything
	if checking {
		// Through the worker even without UserPromptSubmit hooks, so the
		// SessionStart context is ready and the order is kept.
		s.hooks.checking = append(s.hooks.checking, pendingInput{input: input, steer: c.when == SendNow})
		in := s.hookInput(hooks.UserPromptSubmit)
		in.Prompt = input.Text
		s.hooks.jobs <- func() {
			var d hooks.Decision
			if s.hooks.runner.Has(hooks.UserPromptSubmit, "") {
				d = s.hooks.runner.Run(s.ctx, in)
			}
			s.post(evPromptChecked{id: input.ID, decision: d})
		}

		return input
	}
	s.dispatch(input, c.when == SendNow)

	return input
}

// onWithdraw takes back a message until the loop sends it, including
// while hooks or the live context worker are still preparing it.
func (s *Session) onWithdraw(id string) bool {
	if i := slices.IndexFunc(s.hooks.checking, func(p pendingInput) bool { return p.input.ID == id }); i >= 0 {
		s.hooks.checking = slices.Delete(s.hooks.checking, i, i+1)
	} else if !s.withdrawPreparing(id) {
		i := slices.IndexFunc(s.queue, func(in core.UserInput) bool { return in.ID == id })
		if i < 0 {
			return false
		}
		s.queue = slices.Delete(s.queue, i, i+1)
	}
	delete(s.afterTool, id)
	s.emit(InputWithdrawn{At: time.Now(), ID: id})

	return true
}

// onSteerQueued sends every queued message now, in order, as a steer
// sends one, and reports how many it sent. Messages still waiting for
// their hooks go the same way once the hooks allow them. While idle (the
// queue a user interrupt kept) the messages start a run together.
func (s *Session) onSteerQueued() int {
	for i := range s.hooks.checking {
		s.hooks.checking[i].steer = true
	}
	queued := s.queue
	s.queue = nil
	if s.state == StateIdle {
		if len(queued) > 0 {
			s.startRun(queued)
		}

		return len(queued) + len(s.hooks.checking)
	}
	for _, in := range queued {
		s.dispatch(in, true)
	}

	return len(queued) + len(s.hooks.checking)
}

// dispatch starts a run with the message, sends it live, or queues it.
func (s *Session) dispatch(input core.UserInput, steer bool) {
	switch s.state {
	case StateIdle:
		// Messages left queued by an interrupt go out first, in order.
		inputs := slices.Concat(s.queue, []core.UserInput{input})
		s.queue = nil
		s.startRun(inputs)
	case StateRunning:
		if steer && s.sendSteer(input) {
			return
		}
		s.queue = append(s.queue, input)
		if steer {
			s.restartAfterStop = true
			s.interruptLive()
		}
		s.sendAfterTool()
	case StateStarting:
		if steer {
			s.startSteers = append(s.startSteers, input) // sent live once the run starts
			return
		}
		s.queue = append(s.queue, input)
	case StateStopping:
		s.queue = append(s.queue, input)
		if steer {
			s.restartAfterStop = true
		}
	case StateClosed:
	}
}

// sendAfterTool steers the queued SendAfterTool messages into the live run,
// in order, once no model response or tool call is under way.
func (s *Session) sendAfterTool() {
	if s.state != StateRunning || s.modelBusy || len(s.hooks.tools) > 0 || len(s.hooks.running) > 0 || s.hooks.desktopDeciding || len(s.hooks.desktopCalls) > 0 {
		return
	}
	steer := slices.DeleteFunc(slices.Clone(s.queue), func(in core.UserInput) bool { return !s.afterTool[in.ID] })
	if len(steer) == 0 {
		return
	}
	// The coordinator may have started the next request before the
	// session saw ToolFinished. Keep the whole batch queued in that case.
	if run, ok := s.run.(engine.AfterToolRun); ok && !run.ReserveAfterTool(steer) {
		return
	}
	s.queue = slices.DeleteFunc(s.queue, func(in core.UserInput) bool { return s.afterTool[in.ID] })
	for _, in := range steer {
		delete(s.afterTool, in.ID)
		s.dispatch(in, true)
	}
}

// onSettings applies new settings to the live run when it can, and otherwise
// from the next run. Only the fields that changed in this request go to the
// run: one the run did not take, or one that came while it was starting,
// waits for the next run, and a later change never brings it, so the run
// never gains a mode the user was told waits.
func (s *Session) onSettings(next Settings) Applied {
	next, note := s.settlePersistent(next, s.persistent.modes)
	if note != "" {
		s.emit(Notice{At: time.Now(), Level: LevelWarning, Message: note})
	}
	prev := s.settings
	s.settings = next
	s.current.Store(&next) // before the live run hears of it: a child it spawns from now on starts with next
	applied := AppliedNextRun
	var waiting []string
	if s.state == StateRunning && s.run != nil {
		run := s.runLive
		took := s.setLive(prev, next, run)
		s.runLive = took
		waiting = ChangedFields(took, next)
		changed := ChangedFields(prev, next)
		if len(changed) > 0 && !slices.ContainsFunc(changed, func(f string) bool { return slices.Contains(waiting, f) }) {
			applied = AppliedLive
		}
		s.persistentLive(time.Now(), took.Effort != run.Effort, took.Model != run.Model) // the messages follow what the run now sends
	}
	s.emit(SettingsChanged{At: time.Now(), Settings: next, Applied: applied, Waiting: waiting})
	s.saveSettings(next)

	return applied
}

// setLive passes the live run each field that changed from prev to next
// and that the run does not have yet, each even when one before it failed,
// and returns what the run now has. Nothing goes while the run has another
// provider, workspace, or base URL than next: those wait for the next run,
// and a model or mode chosen for them would not fit it. An effort goes only
// with the model it was chosen for.
func (s *Session) setLive(prev, next, run Settings) Settings {
	if run.Provider != next.Provider || run.Workspace != next.Workspace || run.BaseURL != next.BaseURL {
		return run
	}
	took := run
	set := func(changed, has bool, apply func() error) bool {
		return changed && (has || apply() == nil)
	}
	// The model goes when the run has, or this change brings, the effort
	// chosen with it: a run left at persistent must not take a model
	// without the mode.
	withEffort := next.Effort == run.Effort || next.Effort != prev.Effort
	if withEffort && set(next.Model != prev.Model, next.Model == run.Model, func() error { return s.run.SetModel(next.Model) }) {
		took.Model = next.Model
	}
	if took.Model == next.Model && set(next.Effort != prev.Effort, next.Effort == run.Effort, func() error { return s.run.SetEffort(next.Effort) }) {
		took.Effort = next.Effort
	}
	if set(next.ServiceTier != prev.ServiceTier, next.ServiceTier == run.ServiceTier, func() error { return s.run.SetServiceTier(next.ServiceTier) }) {
		took.ServiceTier = next.ServiceTier
	}
	if set(next.AdaptiveEffort != prev.AdaptiveEffort, next.AdaptiveEffort == run.AdaptiveEffort, func() error { return s.run.SetAdaptiveEffort(next.AdaptiveEffort) }) {
		took.AdaptiveEffort = next.AdaptiveEffort
	}
	if set(next.Mode != prev.Mode, next.Mode == run.Mode, func() error { return s.run.SetMode(next.Mode) }) {
		took = took.WithMode(next.Mode)
	}

	return took
}

// InterruptOnce requests a graceful stop, even if a watchdog's first
// request already reached a run whose start event was still in flight.
func (s *Session) InterruptOnce() error {
	_, err := call[struct{}](s, cmdInterrupt{gentle: true})

	return err
}

// interruptLive stops the live run, or the run that is starting.
func (s *Session) interruptLive() {
	s.declinePending(true) // a run waiting for the user cannot stop
	switch s.state {
	case StateRunning:
		s.cancelPreparations()
		s.state = StateStopping
		s.run.Interrupt()
	case StateStarting:
		s.interruptWhenStarted = true
	case StateStopping: // a second interrupt forces the stop
		s.run.Kill()
	case StateIdle, StateClosed:
	}
}
