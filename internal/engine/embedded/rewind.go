package embedded

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/viktordanov/uah-core/harness/inbox"
	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah-core/harness/session"
	"github.com/viktordanov/uah-core/harness/sessionstore"
	"github.com/viktordanov/uah-core/harness/sessionstore/localfile"

	"github.com/viktordanov/uagent/core"

	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/contextprep"
	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/images"
	uahsession "github.com/viktordanov/uah/internal/session"
)

var _ engine.Rewinder = (*Engine)(nil)

var (
	errNotInContext = errors.New("the message is not in the agent's context")
	// errMidTool is Codex's "the selected prompt is a steer": a message that
	// arrived before a tool call the agent had made started cannot be cut
	// at, since the call would run again.
	errMidTool = errors.New("the message reached the agent in the middle of its work; go back to the message that started that work")
)

// Rewind cuts the session's context before the message messageID, as Codex's
// backtrack reverts a thread before a turn: the runner's session items from
// that message (or the first input that went with it) to the last one are
// recorded in the session's rewind log, and every later run's store leaves
// them out (cutStore), so the context builder rebuilds the history without
// them. The session file keeps them. The session must be idle.
func (e *Engine) Rewind(ctx context.Context, sessionID, messageID string) (engine.Rewound, []core.UserInput, error) {
	dir := e.sessionsDir()
	base, err := localfile.New(dir)
	if err != nil {
		return engine.Rewound{}, nil, fmt.Errorf("failed to open the session store: %w", err)
	}
	store, err := withCuts(base, dir, sessionID)
	if err != nil {
		return engine.Rewound{}, nil, err
	}
	items, err := allItems(ctx, store, session.ID(sessionID))
	if err != nil {
		return engine.Rewound{}, nil, err
	}
	from, held, err := rewindPoint(items, messageID)
	if err != nil {
		return engine.Rewound{}, nil, err
	}
	cut := compaction.Rewind{
		At: time.Now().UTC(), MessageID: messageID, Tokens: usageIn(items[:from]),
		From: uint64(items[from].Sequence), To: uint64(items[len(items)-1].Sequence),
	}
	if err := compaction.OpenRewinds(dir, sessionID).Append(cut); err != nil {
		return engine.Rewound{}, nil, err
	}
	// The reviewer's transcript keeps what the rewind dropped.
	e.transcript(sessionID).markDiscarded()
	dropped := externalInputs(items[from:], 0)
	e.last.rewind(sessionID, len(dropped), dropped[0].Text, cut.Tokens, items[from:]...)

	return engine.Rewound{At: cut.At, MessageID: messageID, Tokens: cut.Tokens}, held, nil
}

// rewindPoint finds where a rewind to the message cuts: at its input, or at
// the first of the inputs just before it, which reached the agent with it.
// Adjacent task rules go with the task. All other developer messages
// stay, including the first baseline and a fork's scratch correction.
// held includes input IDs to preserve notification origin.
func rewindPoint(items []sessionstore.Item, messageID string) (from int, held []core.UserInput, err error) {
	at := slices.IndexFunc(items, func(it sessionstore.Item) bool {
		in, ok := it.Data.(inbox.Input)

		return ok && in.Kind == inbox.InputExternal && string(in.ID) == messageID
	})
	if at < 0 {
		return 0, nil, errNotInContext
	}
	from = at
	for from > 0 && items[from-1].Kind == sessionstore.ItemInput {
		in, _ := items[from-1].Data.(inbox.Input)
		if in.Kind == inbox.InputDeveloper && taskRule(in) == "" {
			break
		}
		from--
	}
	if callsWithoutStatus(items[:from]) {
		return 0, nil, errMidTool
	}
	held = externalInputs(items[:at], from)

	return from, held, nil
}

// taskRule requires both a tagged ID and an exact update. An ordinary
// developer message quoting an instruction is not part of the task.
func taskRule(in inbox.Input) string {
	if in.Kind == inbox.InputDeveloper && strings.HasPrefix(string(in.ID), preparedID) {
		var text string
		if json.Unmarshal(in.Payload, &text) == nil && contextprep.IsTaskUpdate(text) {
			return text
		}
	}

	return ""
}

// callsWithoutStatus reports whether a tool call among the items has no
// status: the coordinator would run it again on restore.
func callsWithoutStatus(items []sessionstore.Item) bool {
	type key struct {
		turn session.TurnID
		call string
	}
	open := map[key]bool{}
	for _, it := range items {
		switch d := it.Data.(type) {
		case sessionstore.ModelResponse:
			for _, o := range d.Response.Output {
				if c, ok := o.Data.(llm.ToolCall); ok {
					open[key{d.TurnID, c.CallID}] = true
				}
			}
		case sessionstore.ToolCallStatus:
			delete(open, key{d.TurnID, d.CallID})
		}
	}

	return len(open) > 0
}

// Carry the discovery mode in force at each external input. The
// opening control may precede the cut, or be in the cut itself.
func externalInputs(items []sessionstore.Item, from int) []core.UserInput {
	var tasks discoveryTasks
	var out []core.UserInput
	for i, it := range items {
		in, ok := it.Data.(inbox.Input)
		if ok && in.Kind == inbox.InputControl {
			tasks.observe(i, in)
		}
		if i < from || !ok || in.Kind != inbox.InputExternal {
			continue
		}
		var text string
		if json.Unmarshal(in.Payload, &text) == nil {
			id := string(in.ID)
			if tasks.disabled && uahsession.DiscoverPaths(id) {
				id = uahsession.NoDiscoveryPrefix + id
			}
			out = append(out, core.UserInput{ID: id, Text: text})
		}
	}

	return out
}

// A rewind after a clear can be entirely in its tail. Only discard a
// clear (and summaries based on it) when the cut took its actual anchor.
// A live clear can put its replacement baseline after a pending steer;
// in that case ResetContext identifies the earlier, covered boundary.
func survivingClears(records []compaction.Record, items []sessionstore.Item, cuts compaction.Cuts) []compaction.Record {
	if len(cuts) == 0 || len(records) == 0 {
		return records
	}
	removed := map[string]bool{}
	for _, item := range items {
		if cuts.Hides(uint64(item.Sequence)) {
			if key := contextBoundary(item); key != "" {
				removed[key] = true
			}
		}
	}

	legacyRemoved := false

	return slices.DeleteFunc(records, func(r compaction.Record) bool {
		if r.Trigger == compaction.TriggerClear {
			legacyRemoved = r.Floor > 0 && r.ResetContext == "" && r.ClearBaseline == "" &&
				legacyClearRemoved(items, cuts, r.At)
		}
		if r.ResetContext != "" {
			return removed[r.ResetContext]
		}
		if r.ClearBaseline != "" {
			return removed["developer:"+r.ClearBaseline]
		}

		return legacyRemoved && r.Floor > 0
	})
}

// Older clears did not record an anchor. Use the last response still
// visible when the clear was written. A developer update may already
// belong to the next task. With no evidence of a cut, keep the clear.
func legacyClearRemoved(items []sessionstore.Item, cuts compaction.Cuts, at time.Time) bool {
	before := slices.IndexFunc(cuts, func(c compaction.Rewind) bool { return c.At.After(at) })
	if before < 0 {
		return false
	}
	for _, item := range slices.Backward(items) {
		seq := uint64(item.Sequence)
		if item.Kind != sessionstore.ItemModelResponse || item.RecordedAt.IsZero() || item.RecordedAt.After(at) ||
			cuts[:before].Hides(seq) {
			continue
		}
		return cuts[before:].Hides(seq)
	}

	return false
}

// Rewound clears were removed at store open. A stale summary may fall
// back as far as the surviving clear it carries, never past it.
func (c *compactor) settleLocked(input []llm.Item) {
	if c.settled {
		return
	}
	c.settled = true
	for c.record != nil && c.anchor == nil {
		if restored, ok := c.record.RestoreClear(input); ok {
			c.useProjection(&restored)
			return
		}
		n := len(c.older)
		rewound := c.record.Floor == 0 && len(c.record.ClearedResults) == 0 && c.cuts.After(c.record.At)
		if !rewound && !c.previousClearLocked() {
			return
		}
		if _, err := compaction.Apply(input, *c.record); !errors.Is(err, compaction.ErrMismatch) {
			return
		}
		c.record = nil
		c.used = 0
		if n > 0 {
			c.record, c.older = &c.older[n-1], c.older[:n-1]
		}
	}
}

// A replayed clear can have a different raw floor after removing a
// deadline. Older entries without a clear ID must agree on the floor.
func (c *compactor) previousClearLocked() bool {
	r := c.record
	if r.Floor == 0 || r.Trigger == compaction.TriggerClear || len(c.older) == 0 {
		return false
	}
	prev := c.older[len(c.older)-1]

	return prev.Floor > 0 && prev.ClearID == r.ClearID && (r.ClearID != "" || prev.Floor == r.Floor)
}

// cutStore is the runner's session store without the items the session's
// rewinds cut, so the context builder, the fork, and the usage seed never
// see them. The store still chains each turn to the one before it in the
// file, which may be a cut one: a new turn's PreviousTurnID is set to the
// file's latest turn, which Items saw.
type cutStore struct {
	sessionstore.Store

	cuts compaction.Cuts

	mu       sync.Mutex
	lastTurn map[session.ID]session.TurnID
}

// withCuts puts the session's rewinds in front of the store.
func withCuts(store sessionstore.Store, dir, id string) (sessionstore.Store, error) {
	cuts, err := compaction.OpenRewinds(dir, id).Records()
	if err != nil {
		return nil, err
	}
	if len(cuts) == 0 {
		return store, nil
	}

	return &cutStore{Store: store, cuts: cuts, lastTurn: map[session.ID]session.TurnID{}}, nil
}

func (c *cutStore) Items(ctx context.Context, id session.ID, after sessionstore.Sequence, limit int) (sessionstore.Page, error) {
	page, err := c.Store.Items(ctx, id, after, limit)
	if err != nil {
		return page, fmt.Errorf("failed to read session %q: %w", id, err)
	}
	c.mu.Lock()
	for _, it := range page.Items {
		if t, ok := it.Data.(session.Turn); ok {
			c.lastTurn[id] = t.ID
		}
	}
	c.mu.Unlock()
	page.Items = slices.DeleteFunc(page.Items, func(it sessionstore.Item) bool { return c.cuts.Hides(uint64(it.Sequence)) })

	return page, nil
}

func (c *cutStore) AppendTurn(ctx context.Context, id session.ID, turn session.Turn) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if last, ok := c.lastTurn[id]; ok {
		turn.PreviousTurnID = last
	}
	if err := c.Store.AppendTurn(ctx, id, turn); err != nil {
		return fmt.Errorf("failed to record a turn: %w", err)
	}
	c.lastTurn[id] = turn.ID

	return nil
}

// rewind drops what a rewind cut from the session's last request, for
// /context: its last n user messages, the first of which is first. used is
// the context the last response before them reported. A request that does
// not end that way is forgotten, so /context never shows what the model no
// longer sees.
func (l *lastRequests) rewind(sessionID string, n int, first string, used int64, dropped ...sessionstore.Item) {
	l.mu.Lock()
	defer l.mu.Unlock()
	last, ok := l.sessions[sessionID]
	if !ok {
		return
	}
	at, seen := len(last.req.Input), 0
	for at > 0 && seen < n {
		at--
		if compaction.IsUserMessage(last.req.Input[at]) {
			seen++
		}
	}
	text, _ := images.Split(first)
	if seen < n || !sameText(last.req.Input[at], text) {
		delete(l.sessions, sessionID)

		return
	}
	// The cached request has no message IDs. Trim only the exact scoped
	// messages that the store cut just before the first user input.
	var rules []string
	for _, item := range dropped {
		in, _ := item.Data.(inbox.Input)
		if in.Kind == inbox.InputExternal {
			break
		}
		if text := taskRule(in); text != "" {
			rules = append(rules, text)
		}
	}
	for _, rule := range slices.Backward(rules) {
		if at == 0 || !sameText(last.req.Input[at-1], rule) {
			delete(l.sessions, sessionID)

			return
		}
		at--
	}
	last.req.Input, last.input, last.output = slices.Clone(last.req.Input[:at]), used, nil
	l.sessions[sessionID] = last
}

func sameText(item llm.Item, text string) bool {
	msg, ok := item.Data.(llm.Message)

	return ok && msg.Text == text
}
