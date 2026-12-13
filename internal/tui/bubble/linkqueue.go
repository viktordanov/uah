package bubble

import (
	"context"
	"slices"

	"github.com/viktordanov/uah/internal/tui/state"
	"github.com/viktordanov/uah/internal/tui/term"
)

// A run can have many answers. Bound the work per command independently
// of the run count and let search keep reading while one lookup is busy.
const linkBatchSize = 32

type linkQueue struct {
	generation int64
	keys       []string // includes the active prefix until its result arrives
	active     *linkRequest
}

type linkRequest struct {
	cancel context.CancelFunc
	count  int
}

type linkResult struct {
	request *linkRequest
	links   state.LinksResolved
}

func (q *linkQueue) stop() {
	if q.active != nil {
		q.active.cancel()
		q.active = nil
	}
}

func (q *linkQueue) reset(generation int64) {
	q.stop()
	*q = linkQueue{generation: generation}
}

func (m *Model) queueLinks(e state.EffResolveLinks) term.Cmd {
	q := &m.links
	if q.generation != e.Generation {
		q.reset(e.Generation)
	}
	idle := len(q.keys) == 0
	for _, msg := range e.Messages {
		q.keys = append(q.keys, msg.Key)
	}
	if !idle || len(e.Messages) == 0 {
		return nil
	}
	// Reuse candidate words already extracted for a live message. A
	// large page must not keep the rest of its text in this command.
	if len(e.Messages) > linkBatchSize {
		e.Messages = slices.Clone(e.Messages[:linkBatchSize])
	}

	return m.startLinks(e, len(e.Messages))
}

// Only the update loop reads items. A queued answer may have changed
// or disappeared by now, so snapshot just this batch's current text.
func (m *Model) requestLinks() term.Cmd {
	q := &m.links
	if q.generation != m.st.TranscriptGen || m.st.Quitting {
		q.reset(m.st.TranscriptGen)

		return nil
	}
	if m.st.FileLinks == "" || m.st.FileLinks == state.LinksOff {
		// The reducer already marked these messages as requested. Keep
		// their keys so turning links back on can retry the cancelled batch.
		q.stop()

		return nil
	}
	if q.active != nil || len(q.keys) == 0 || m.st.Settings.Workspace == "" {
		return nil
	}

	n := min(len(q.keys), linkBatchSize)
	e := state.EffResolveLinks{Generation: q.generation, Workspace: m.st.Settings.Workspace, Home: m.st.Home}
	e.Messages = make([]state.LinkWords, 0, n)
	for _, key := range q.keys[:n] {
		if it, ok := m.st.Item(key); ok && it.Kind == state.KindAssistant && !it.Streaming && it.Text != "" {
			e.Messages = append(e.Messages, state.LinkWords{Key: key, Text: it.Text})
		}
	}

	return m.startLinks(e, n)
}

func (m *Model) startLinks(e state.EffResolveLinks, n int) term.Cmd {
	ctx, cancel := context.WithCancel(m.ctx)
	req := &linkRequest{cancel: cancel, count: n}
	m.links.active = req

	return func() term.Msg {
		defer cancel()
		out := resolveLinks(e, func() bool { return ctx.Err() != nil })
		if ctx.Err() != nil {
			return nil
		}

		// Even an empty batch or a missing workspace must release the queue.
		return linkResult{request: req, links: out}
	}
}

func (m Model) onLinksResolved(msg linkResult) (term.Model, term.Cmd) {
	q := &m.links
	if msg.request == nil || msg.request != q.active || msg.links.Generation != m.st.TranscriptGen {
		return m, nil
	}
	q.stop()
	clear(q.keys[:msg.request.count])
	q.keys = q.keys[msg.request.count:]
	if len(q.keys) == 0 {
		q.keys = nil
	}

	var effects []state.Effect
	if len(msg.links.Messages) > 0 {
		m.st, effects = state.Reduce(m.st, msg.links)
	}
	cmds := m.apply(effects)
	cmds = append(cmds, m.requestLinks())

	return m, term.Batch(cmds...)
}
