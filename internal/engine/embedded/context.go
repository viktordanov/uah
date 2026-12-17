package embedded

import (
	"slices"
	"sync"

	"github.com/viktordanov/uah-core/harness/llm"

	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/contextusage"
	"github.com/viktordanov/uah/internal/persistent"
)

// Each session retains its latest model request while the advisor and
// patch rules can still read it. At run end only the context meter remains.
type lastRequests struct {
	mu       sync.Mutex
	sessions map[string]lastRequest
}

type lastRequest struct {
	input int64
	live  *exchange
	idle  contextusage.Snapshot
}

type exchange struct {
	owner  *requestRecorder
	req    llm.Request
	output []llm.Item
	// effort is the session's effort for the request, before adaptive
	// effort lowered it ("ultra" at ultra). remote holds the compaction
	// item the transport put in place of its placeholder.
	effort string
	remote remoteItem
}

func (l *lastRequests) get(id string) (lastRequest, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	last, ok := l.sessions[id]

	return last, ok
}

func (r lastRequest) snapshot() contextusage.Snapshot {
	if r.live != nil {
		return contextusage.Measure(r.live.req)
	}

	return r.idle
}

// Each switcher gets its own recorder. A late response from a cancelled
// run must not repopulate the cache or replace the next run's request.
type requestRecorder struct {
	last   *lastRequests
	id     string
	closed bool // guarded by last.mu
}

func (l *lastRequests) recorder(id string) *requestRecorder {
	return &requestRecorder{last: l, id: id}
}

func (r *requestRecorder) record(req llm.Request, resp llm.Response, effort string, item remoteItem) {
	l := r.last
	l.mu.Lock()
	defer l.mu.Unlock()
	if r.closed {
		return
	}
	if l.sessions == nil {
		l.sessions = map[string]lastRequest{}
	}
	l.sessions[r.id] = lastRequest{
		input: resp.Usage.InputTokens,
		live:  &exchange{owner: r, req: req, output: resp.Output, effort: effort, remote: item},
	}
}

// close runs after the tools stop. Measure outside the shared lock so
// other sessions can keep working, then replace only our own exchange.
func (r *requestRecorder) close() error {
	l := r.last
	l.mu.Lock()
	r.closed = true
	last := l.sessions[r.id]
	l.mu.Unlock()
	if last.live == nil || last.live.owner != r {
		return nil
	}

	meter := last.snapshot()
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.sessions[r.id].live == last.live {
		l.sessions[r.id] = lastRequest{input: last.input, idle: meter}
	}

	return nil
}

// forget drops a session's last request.
func (l *lastRequests) forget(sessionID string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.sessions, sessionID)
}

// transcript is what the advisor reads for the call callID: the session's
// last request as sent, without its system message, which comes apart,
// then its response up to and including the call, and a placeholder
// result for each call in it still without one, with the remote
// compaction item the request carried. ok is false when that
// response does not hold the call: a later request replaced it, or none
// was recorded.
func (l *lastRequests) transcript(sessionID, callID string) (advisorTranscript, bool) {
	entry, _ := l.get(sessionID)
	last := entry.live
	if last == nil {
		return advisorTranscript{}, false
	}
	at := slices.IndexFunc(last.output, func(item llm.Item) bool {
		c, ok := item.Data.(llm.ToolCall)
		return ok && item.Type == llm.ItemToolCall && c.CallID == callID
	})
	if at < 0 {
		return advisorTranscript{}, false
	}
	t := advisorTranscript{call: callID, model: last.req.Model.ID, effort: last.effort, remote: last.remote}
	history := last.req.Input
	if len(history) > 0 {
		if m, ok := history[0].Data.(llm.Message); ok && m.Role == llm.RoleSystem {
			t.system, history = m.Text, history[1:]
		}
	}
	for _, tool := range last.req.Tools {
		t.tools = append(t.tools, tool.Name)
	}
	// Both advisor backends read the conversation without tool schemas.
	items := llm.InputForTools(slices.Concat(history, last.output[:at+1]), nil)
	t.items = withoutPersistentMode(withPendingResults(items, callID))

	return t, true
}

// withoutPersistentMode drops persistent mode's messages: they are the
// session's, not the advisor's, whose one-shot advice they would steer.
func withoutPersistentMode(items []llm.Item) []llm.Item {
	return slices.DeleteFunc(items, func(item llm.Item) bool {
		m, ok := item.Data.(llm.Message)
		if !ok || item.Type != llm.ItemMessage || m.Role != llm.RoleDeveloper {
			return false
		}
		kind, _ := persistent.Parse(m.Text)

		return kind != persistent.KindNone
	})
}

// ContextUsage breaks the session's last request down by what fills the
// context. ok is false before its first model request.
func (e *Engine) ContextUsage(sessionID string) (contextusage.Usage, bool) {
	last, ok := e.last.get(sessionID)
	if !ok {
		return contextusage.Usage{}, false
	}
	meter := last.snapshot()
	window := compaction.ContextWindow(meter.Model, e.cfg.ContextWindow, e.models.Window)

	return meter.Analyze(last.input, window, e.cfg.Compaction, e.cfg.InstructionFiles), true
}
