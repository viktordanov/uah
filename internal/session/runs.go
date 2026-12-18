package session

import (
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/mcp"
)

// startRun starts a run with the messages. The engine starts it on another
// goroutine and the loop gets evStarted.
func (s *Session) startRun(inputs []core.UserInput) {
	// Injected messages that waited for a run go first (Inject).
	s.noteFirstPrompt(inputs)
	inputs, s.startHeld, s.held = slices.Concat(s.held, inputs), s.held, nil
	clear(s.wake)
	s.quiet = false
	s.state = StateStarting
	s.markSent(inputs)
	s.noteGoalRun()
	if s.reviewStop != nil { // the note is not the user's: it is never queued again
		inputs = append([]core.UserInput{{ID: uuid.NewString(), Text: reviewRunningNote(s.reviewerID), Role: core.RoleDeveloper}}, inputs...)
	}
	s.settleRun()
	s.runLive = s.settings                                    // what the run starts with; setLive tracks what it takes
	inputs = append(s.persistentStart(time.Now()), inputs...) // uah's, as the note
	req := s.settings.request(s.id, inputs)
	started := make(chan struct{})
	opts := engine.Options{
		Started:                 started,
		CacheLease:              s.cacheLease,
		DesktopDispatched:       s.desktopDispatched,
		ScriptedDesktopFinished: s.scriptedDesktopFinished,
		Subagent:                s.subagent,
		ServiceTier:             s.settings.ServiceTier, AdaptiveEffort: s.settings.AdaptiveEffort, Mode: s.settings.Mode, Compact: s.compactPending, CompactFocus: s.compactFocus,
		Clear: s.clearPending, ClearID: s.clearID, ClearApplied: func(id string) { s.post(evDo(func() { s.acceptClear(id) })) },
		Ask: s.askFunc(false), AskAnytime: s.askFunc(true), AskUser: s.askUserFunc(false), AskUserAnytime: s.askUserFunc(true), Notify: s.notify, Inject: s.Inject, Stream: s.stream,
		Goal: s.goalToolFunc(), Continue: s.continueFunc(), Settings: s.liveSettings, Grants: s.grants,
	}
	sink := func(e core.Event) { s.in <- evRun{event: e} }
	go func() {
		run, err := s.eng.Start(s.ctx, req, opts, sink)
		s.in <- evStarted{run: run, err: err, inputs: inputs, started: started}
	}()
}

// liveSettings are the session's settings now, which a run's subagents
// start with; any goroutine may call it.
func (s *Session) liveSettings() engine.LiveSettings {
	c := s.current.Load()

	return engine.LiveSettings{Model: c.Model, Effort: c.Effort, ServiceTier: c.ServiceTier, AdaptiveEffort: c.AdaptiveEffort, Mode: c.Mode, PersistentHistory: s.persistentHistory.Load()}
}

// markSent records messages that went to the runner until it echoes them.
func (s *Session) markSent(inputs []core.UserInput) {
	ids := make([]string, 0, len(inputs))
	origins := make([]string, 0, len(inputs))
	for _, in := range inputs {
		s.sent[in.ID] = true
		ids = append(ids, in.ID)
		origins = append(origins, in.Origin)
	}
	s.emit(InputSent{At: time.Now(), IDs: ids, Origins: origins})
}

// onStarted handles a run that started or failed to start, and reports
// whether the session closed.
func (s *Session) onStarted(m evStarted) bool {
	defer close(m.started)
	clearAt := s.startClearAt
	s.startClearAt = 0
	held := s.startHeld
	s.startHeld = nil
	if m.err != nil {
		s.endPersistentRun()
		// The injected messages wait for the next run again; the rest failed.
		s.held = slices.Concat(held, s.held)
		ids := make([]string, 0, len(m.inputs))
		for _, in := range slices.Concat(m.inputs, s.startSteers) {
			delete(s.sent, in.ID)
			if !slices.ContainsFunc(held, func(h core.UserInput) bool { return h.ID == in.ID }) {
				ids = append(ids, in.ID)
			}
		}
		s.startSteers = nil
		if len(ids) > 0 { // a run started for injected messages fails none of the user's
			s.emit(InputFailed{At: time.Now(), IDs: ids, Reason: m.err.Error()})
		}
		s.emit(Notice{At: time.Now(), Level: LevelError, Message: m.err.Error(), StartFailed: true})
		s.interruptWhenStarted, s.restartAfterStop = false, false
		s.state = StateIdle
		if s.closeReply != nil {
			s.finishClose(nil)

			return true
		}
		s.emit(Idle{At: time.Now()})

		return false
	}
	s.run = m.run
	s.state = StateRunning
	go func() {
		result, err := m.run.Wait()
		s.in <- evEnded{result: result, err: err}
	}()
	steers := s.startSteers
	s.startSteers = nil
	for i := range len(steers) + 1 {
		if i+1 == clearAt {
			s.forwardClear()
		}
		if i == len(steers) {
			break
		}
		in := steers[i]
		if !s.sendSteer(in) {
			s.queue = append(s.queue, in)
		}
	}
	if s.interruptWhenStarted || s.closeReply != nil {
		s.interruptWhenStarted = false
		s.interruptLive()
	}

	return false
}

// onRunEvent passes a run event on and notes what hooks and delivery need.
func (s *Session) onRunEvent(e core.Event) {
	s.emit(e)
	switch v := e.(type) {
	case core.RunStarted:
		s.hooks.runID = v.RunID
	case core.ToolCalled:
		if !s.hooks.desktopAtRequest && len(s.hooks.desktopCalls) == 0 {
			// The last occurrence wins during translation. Once started,
			// operations are independent of any later reuse of this ID.
			if v.Name == mcp.ComputerTool {
				delete(s.hooks.tools, v.CallID)
			} else {
				s.hooks.tools[v.CallID] = v
			}
			s.hooks.desktopDeciding = v.Name == mcp.ComputerTool && len(s.hooks.tools) == 0 && len(s.hooks.running) == 0
		}
	case core.ToolStarted:
		s.hooks.rememberStart(v)
	case core.TurnStarted:
		s.beginTurn(v.TurnID)
		// ToolCalled follows ModelResponded. Keep the snapshot through
		// those calls even if the operation finishes during inference.
		s.hooks.desktopAtRequest = len(s.hooks.desktopCalls) != 0
	case core.ModelResponded:
		s.modelBusy = false
	case core.ToolFinished:
		s.postToolUse(v)
		s.sendAfterTool()
	}
	if m, ok := e.(core.DeveloperMessage); ok { // the runner recorded it (Inject)
		s.injected = slices.DeleteFunc(s.injected, func(in core.UserInput) bool { return in.ID == m.ID })
		s.notePersistent(m.Text)
	}
	s.onGoalRunEvent(e)
	s.sendGoalSteer() // one held while the run started
	s.noteCompaction(e)
	if m, ok := e.(core.UserMessage); ok && s.sent[m.ID] {
		delete(s.sent, m.ID)
		s.emit(InputDelivered{At: time.Now(), ID: m.ID})
	}
}

// TurnStarted follows every status from the preceding translation, even
// when the decoder suppressed a repeated refusal. Release only unstarted
// calls; sendAfterTool still checks for live operations and inference.
func (s *Session) beginTurn(id string) {
	if len(s.hooks.tools) != 0 || s.hooks.desktopDeciding || s.hooks.desktopAtRequest {
		clear(s.hooks.tools)
		s.hooks.desktopDeciding = false
		s.sendAfterTool()
	}
	s.modelBusy = true
	if run, ok := s.run.(engine.AfterToolRun); ok {
		run.TurnReady(id)
	}
}

// onEnded handles the end of a run and reports whether the session closed.
func (s *Session) onEnded(m evEnded) bool {
	s.cancelPreparations()
	s.run = nil
	s.endPersistentRun()
	// The run never read them: the next one takes them up, as held
	// messages go out, as the user's, since a run of developer messages
	// alone asks the model for no response.
	for i := range s.injected {
		s.injected[i].Role = ""
		s.wakeFor(s.injected[i].ID)
	}
	s.held, s.injected = slices.Concat(s.injected, s.held), nil // the run never read them
	s.noteLast(nil)
	s.declinePending(false)
	if m.err != nil {
		s.emit(Notice{At: time.Now(), Level: LevelError, Message: m.err.Error()})
	}
	userStopped := s.state == StateStopping && !s.restartAfterStop
	s.quiet = userStopped
	s.endGoalRun(m.result, m.err, userStopped)
	s.requeueUnread(userStopped && s.closeReply == nil) // a close keeps them queued too
	s.live, s.modelBusy = nil, false
	clear(s.afterTool) // they go out with the next run, or stay queued
	if len(s.sent) > 0 {
		ids := make([]string, 0, len(s.sent))
		for id := range s.sent {
			ids = append(ids, id)
		}
		slices.Sort(ids)
		clear(s.sent)
		s.emit(InputFailed{At: time.Now(), IDs: ids, Reason: fmt.Sprintf("the run ended (%s) before the runner accepted them", m.result.Status)})
	}
	if s.closeReply != nil {
		s.finishClose(m.err)

		return true
	}
	s.state = StateIdle
	s.restartAfterStop = false
	clear(s.hooks.tools)
	clear(s.hooks.running)
	clear(s.hooks.desktopCalls)
	s.hooks.desktopDeciding = false
	s.hooks.desktopAtRequest = false
	clear(s.hooks.desktop)
	if len(s.queue) > 0 && !userStopped {
		inputs := s.queue
		s.queue = nil
		s.startRun(inputs)

		return false
	}
	if len(s.hooks.checking) > 0 {
		return false // a message is on its way through its hooks
	}
	if !userStopped && s.checkStop() {
		return false
	}
	s.goIdle(userStopped)

	return false
}

// requeueUnread puts messages sent into the run that it never read back at
// the front of the queue. After a user stop they show as queued again.
func (s *Session) requeueUnread(userStopped bool) {
	var unread []core.UserInput
	for _, in := range s.live {
		if s.sent[in.ID] {
			delete(s.sent, in.ID)
			unread = append(unread, in)
		}
	}
	s.queue = slices.Concat(unread, s.queue)
	if userStopped {
		for _, in := range unread {
			s.emit(InputQueued{At: time.Now(), Input: in})
		}
	}
}

// finishClose runs SessionEnd hooks and answers the pending Close.
func (s *Session) finishClose(err error) {
	s.sessionEnd(s.ctx)
	s.state = StateClosed
	s.closeReply <- err
}

// emit sends on the ordered output stream. Only the loop goroutine calls it.
// evNotify is an engine event from outside a run (Options.Notify).
type evNotify struct{ event core.Event }

// notify hands an engine event to the loop; it drops it once the session
// has closed.
func (s *Session) notify(e core.Event) { s.post(evNotify{event: e}) }

func (s *Session) emit(e core.Event) {
	s.out <- e
}
