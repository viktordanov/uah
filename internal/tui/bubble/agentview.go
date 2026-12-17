package bubble

import (
	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/internal/tui/state"
	"github.com/viktordanov/uah/internal/tui/term"
)

// Messages of the agent view: a watch that opened, and a batch of the
// watched agent's events. gen drops batches of a watch that ended.
type (
	// agentOpenedMsg is a watch that opened for the view request intent
	// (Model.viewIntent).
	agentOpenedMsg struct {
		w      *session.AgentWatch
		err    error
		gen    int // the session that requested this watch
		watch  int // on reopen, the watch that ended
		intent int
		// reopen is a watch opened again for the view shown, after its
		// events ended (onAgentWatchEnded).
		reopen bool
	}
	agentEventsMsg struct {
		gen     int
		id      string
		events  []core.Event
		batches <-chan []core.Event
	}
	// agentWatchEndedMsg says a watch's events ended.
	agentWatchEndedMsg struct {
		gen int
		id  string
	}
)

// onAgentMsg routes the agent view's messages.
func (m Model) onAgentMsg(msg term.Msg) (term.Model, term.Cmd) {
	switch msg := msg.(type) {
	case agentOpenedMsg:
		return m.onAgentOpened(msg)
	case agentEventsMsg:
		return m.onAgentEvents(msg)
	case agentWatchEndedMsg:
		return m.onAgentWatchEnded(msg)
	}

	return m, nil
}

// watchAgent starts following an agent of the session, for the latest
// view request.
func (m Model) watchAgent(id string) term.Cmd { return m.watchAgentFor(id, m.viewIntent, false) }

// watchAgentFor starts following an agent for the view request intent, or
// again for the view shown (reopen).
func (m Model) watchAgentFor(id string, intent int, reopen bool) term.Cmd {
	sess, gen, watch := m.sess, m.gen, m.watchGen

	return func() term.Msg {
		msg := agentOpenedMsg{gen: gen, watch: watch, intent: intent, reopen: reopen}
		if sess == nil {
			msg.err = errNoSession
		} else {
			msg.w, msg.err = sess.WatchAgent(id)
		}

		return msg
	}
}

// onAgentOpened shows the agent's transcript and follows its events, in
// batches as the session's are. A watch that opened after a later view
// request (a switch, a close, or answered questions that called off their
// ctrl+o view) is stopped unseen, so a slow open never moves the user. A
// watch opened again for the view still shown is kept, though a view
// still opening was called off meanwhile, since the shown view's events
// ended and nothing else would bring them back.
func (m Model) onAgentOpened(msg agentOpenedMsg) (term.Model, term.Cmd) {
	shown := msg.reopen && msg.w != nil && m.st.View != nil && m.st.View.ID == msg.w.ID
	stale := msg.gen != m.gen || (msg.reopen && msg.watch != m.watchGen)
	if stale || (msg.intent != m.viewIntent && !shown) {
		if msg.w != nil {
			msg.w.Stop()
		}

		return m, nil
	}
	if msg.err != nil {
		return m.dispatch(state.Failed{Err: msg.err})
	}
	m.stopWatch()
	m.watch = msg.w
	if msg.intent == m.viewIntent {
		m.watchIntent = msg.intent
	}
	m.watchGen++
	batches := make(chan []core.Event)
	go batch(msg.w.Next, batches)
	w := msg.w
	updated, cmd := m.dispatch(state.AgentViewOpened{ID: w.ID, Nickname: w.Nickname, History: w.History, Events: w.Events})

	return updated, term.Batch(cmd, nextAgent(m.watchGen, w.ID, batches))
}

func (m Model) onAgentEvents(msg agentEventsMsg) (term.Model, term.Cmd) {
	if msg.gen != m.watchGen {
		// A watch that ended: keep reading until its batches close, so its
		// batch goroutine is not left blocked on a send.
		return m, nextAgent(msg.gen, msg.id, msg.batches)
	}
	m.st, _ = state.Reduce(m.st, state.AgentEvents{ID: msg.id, Events: msg.events})

	return m, term.Batch(m.afterChange(), nextAgent(msg.gen, msg.id, msg.batches))
}

// onAgentWatchEnded reopens the view when the watch closed while it was
// still shown: the manager closes a view that fell a whole queue behind,
// and opening it again catches up. When the agent's session closed, the
// reopened watch is closed too and brings its whole transcript from disk;
// the view then stays as it is.
func (m Model) onAgentWatchEnded(msg agentWatchEndedMsg) (term.Model, term.Cmd) {
	if msg.gen != m.watchGen || m.watch == nil || m.watch.Closed || m.st.View == nil || m.st.View.ID != msg.id {
		return m, nil
	}

	return m, m.watchAgentFor(msg.id, m.watchIntent, true) // a newer request still opening wins
}

// nextAgent waits for the watched agent's next batch, and reports when its
// events end.
func nextAgent(gen int, id string, batches <-chan []core.Event) term.Cmd {
	return func() term.Msg {
		events, ok := <-batches
		if !ok {
			return agentWatchEndedMsg{gen: gen, id: id}
		}

		return agentEventsMsg{gen: gen, id: id, events: events, batches: batches}
	}
}

// stopWatch ends the current watch, if any.
func (m *Model) stopWatch() {
	if m.watch != nil {
		m.watch.Stop()
		m.watch = nil
		m.watchGen++
	}
}

// sendToAgent gives the watched agent a message.
func (m Model) sendToAgent(text string, when session.When) term.Cmd {
	w := m.watch

	return m.calls.next(func() term.Msg {
		if w == nil {
			return nil
		}
		if err := w.Send(text, when); err != nil {
			return state.Failed{Err: err}
		}

		return nil
	})
}

// steerAgentQueue sends the watched agent's queued messages now.
func (m Model) steerAgentQueue() term.Cmd {
	w := m.watch

	return m.calls.next(func() term.Msg {
		if w == nil || w.SteerQueued == nil {
			return nil
		}
		if err := w.SteerQueued(); err != nil {
			return state.Failed{Err: err}
		}

		return nil
	})
}
