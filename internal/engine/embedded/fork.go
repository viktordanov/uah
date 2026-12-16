package embedded

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/viktordanov/uah-core/harness/inbox"
	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah-core/harness/operation"
	"github.com/viktordanov/uah-core/harness/session"
	"github.com/viktordanov/uah-core/harness/sessionstore"
	"github.com/viktordanov/uah-core/harness/sessionstore/localfile"

	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/engine"
)

var _ engine.Forker = (*Engine)(nil)

// Fork creates the session childID from the parent's history as it was
// when the model made the call callID: every item before the turn that
// made it that no rewind cut, written in one go as the runner's session
// store writes them, the compactions that applied to it, and its web
// searches, and effort updates off when the backend rejected them. The child's
// first run adds its messages after them, so its first model request
// starts with the items of the parent's request that made the call.
//
// The runner's own Store.Fork (v0.1.1) is not used: it drops the operation
// snapshots of inherited tool calls, so their results would be missing from
// the child's context.
func (e *Engine) Fork(ctx context.Context, parentID, childID, callID string) error {
	dir := e.sessionsDir()
	store, err := localfile.New(dir)
	if err != nil {
		return fmt.Errorf("failed to open the session store: %w", err)
	}
	history, ok := boundedFork(ctx, store, dir, parentID, callID)
	if !ok {
		history, err = fullFork(ctx, store, dir, parentID, callID)
		if err != nil {
			return err
		}
	}

	return createFork(ctx, history, dir, parentID, childID)
}

func fullFork(ctx context.Context, store *localfile.Store, dir, parentID, callID string) (forkHistory, error) {
	cuts, err := compaction.OpenRewinds(dir, parentID).Records()
	if err != nil {
		return forkHistory{}, err
	}
	items, err := allItems(ctx, store, session.ID(parentID))
	if err != nil {
		return forkHistory{}, err
	}
	records, _, err := compaction.OpenLog(dir, parentID).Records()
	if err != nil {
		return forkHistory{}, err
	}
	// A child has no rewind log. Resolve the parent's clear anchors
	// before dropping the cut items and renumbering the rest.
	records = survivingClears(records, items, cuts)
	items = slices.DeleteFunc(items, func(item sessionstore.Item) bool { return cuts.Hides(uint64(item.Sequence)) })
	cut, at, err := forkPoint(items, callID)
	if err != nil {
		return forkHistory{}, err
	}
	if callsWithoutStatus(items[:cut]) {
		return forkHistory{}, errors.New("cannot fork with an untranslated tool call")
	}

	if i := slices.IndexFunc(records, func(r compaction.Record) bool { return r.At.After(at) }); i >= 0 {
		records = records[:i]
	}

	return forkHistory{items: items[:cut], records: records}, nil
}

// forkTempPath is sessions/<id>.forktmp: the parent's $TMPDIR, which the
// fork's copied history names, until a run of the fork records its
// correction (forkNote). It is a file, so the correction survives a first
// run that fails before recording it, a close, and a resume in a new
// process.
func forkTempPath(dir, id string) string { return filepath.Join(dir, id+".forktmp") }

// namesPath reports whether a developer message of the items, such as the
// prepared context, names path.
func namesPath(items []sessionstore.Item, path string) bool {
	quoted, err := json.Marshal(path)
	if err != nil {
		return false
	}
	needle := quoted[1 : len(quoted)-1] // as the payload, a JSON string, spells it

	return slices.ContainsFunc(items, func(item sessionstore.Item) bool {
		in, ok := item.Data.(inbox.Input)
		return ok && in.Kind == inbox.InputDeveloper && bytes.Contains(in.Payload, needle)
	})
}

// SetCacheKey makes the session's model requests use key as their prompt
// cache key.
func (e *Engine) SetCacheKey(sessionID, key string) {
	if key == "" || key == sessionID {
		e.cacheKeys.Delete(sessionID)

		return
	}
	e.cacheKeys.Store(sessionID, key)
}

// cacheKey is the session's prompt cache key, "" for its ID.
func (e *Engine) cacheKey(sessionID string) string {
	k, _ := e.cacheKeys.Load(sessionID)
	s, _ := k.(string)

	return s
}

func (e *Engine) sessionsDir() string { return filepath.Join(e.cfg.StateDir, "sessions") }

// allItems reads a session's whole history, in one page: localfile reads
// the whole file for each.
func allItems(ctx context.Context, store sessionstore.Store, id session.ID) ([]sessionstore.Item, error) {
	var items []sessionstore.Item
	after := sessionstore.BeforeFirst
	for {
		page, err := store.Items(ctx, id, after, math.MaxInt)
		if err != nil {
			return nil, fmt.Errorf("failed to read session %q: %w", id, err)
		}
		items = append(items, page.Items...)
		if !page.More {
			return items, nil
		}
		after = page.NextAfter
	}
}

// forkPoint finds the turn whose model response made the call: the fork
// keeps the items before that turn, which are the input of the request
// that made the call. at is when the response was recorded.
func forkPoint(items []sessionstore.Item, callID string) (cut int, at time.Time, err error) {
	var turn session.TurnID
	for _, item := range items {
		r, ok := item.Data.(sessionstore.ModelResponse)
		if ok && slices.ContainsFunc(r.Response.Output, func(o llm.Item) bool {
			c, ok := o.Data.(llm.ToolCall)
			return ok && c.CallID == callID
		}) {
			turn, at = r.TurnID, item.RecordedAt

			break
		}
	}
	for i, item := range items {
		if t, ok := item.Data.(session.Turn); ok && turn != "" && t.ID == turn {
			return i, at, nil
		}
	}

	return 0, time.Time{}, fmt.Errorf("the call %q is not in the parent's history", callID)
}

// forkOperations makes the same cancellations for the saved child and
// for the clear boundary check before its compaction log is published.
func forkOperations(ops []operation.Operation, last map[operation.ID]operation.Operation) []operation.Operation {
	out := slices.Clone(ops)
	for i, op := range out {
		if !finalOperation(last[op.ID].Status) {
			out[i].Status = operation.StatusCanceled
		}
	}

	return out
}

// replay appends the parent's items to the child in one write, in the lines
// the store's Append methods write (localfile's encodeRecord;
// TestLogStore_WritesAsLocalfile pins the encoding, so the file is not
// read back). The store resumes an operation from the state its
// first tool-call status recorded, kept current by operation lines the
// copy leaves out, so each is followed by an operation line with the last
// status the parent's items show: the child's run never starts the parent's
// work again. A tool call whose operation had not ended is recorded as
// canceled.
func replay(path string, items []sessionstore.Item) error {
	last, saved, now := lastOperations(items), map[operation.ID]bool{}, time.Now().UTC()
	var prev session.TurnID
	var out []byte
	var n sessionstore.Sequence
	for _, item := range items {
		rec := itemRecord{Item: item}
		var ended []operation.Operation
		switch d := item.Data.(type) {
		case inbox.Input, sessionstore.ModelResponse:
		case session.Turn:
			d.PreviousTurnID, prev = prev, d.ID // a rewind may have cut the turn before it
			rec.Item.Data = d
		case sessionstore.ToolCallStatus:
			rec.Operations, d.Operations = forkOperations(d.Operations, last), nil
			for _, op := range rec.Operations {
				if l := last[op.ID]; !saved[op.ID] && finalOperation(l.Status) && l.Status != op.Status {
					op.Status, op.State = l.Status, nil // the item has the state; an ended operation's is never read
					ended = append(ended, op)
				}
				saved[op.ID] = true
			}
			rec.Item.Data = d
		default: // a fork of the runner's own: its inherited calls have no results to keep
			continue
		}
		n++
		rec.Item.Sequence, rec.Item.RecordedAt = n, now
		line, err := logLine("item", rec)
		out = append(out, line...)
		for _, op := range ended {
			if err == nil {
				line, err = logLine("operation", struct{ Operation operation.Operation }{op})
				out = append(out, line...)
			}
		}
		if err != nil {
			return fmt.Errorf("failed to copy the parent's history: %w", err)
		}
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	if err == nil {
		err = writeSyncClose(f, out)
	}
	if err != nil {
		return fmt.Errorf("failed to copy the parent's history: %w", err)
	}

	return nil
}

// logLine is a record of the session file, as localfile's encodeRecord
// writes it.
func logLine(kind string, v any) ([]byte, error) {
	data, err := json.Marshal(v)
	if err == nil {
		data, err = json.Marshal(struct {
			Type string         `json:"type"`
			Data jsontext.Value `json:"data"`
		}{kind, data})
	}

	return append(data, '\n'), err
}

// lastOperations are the operations' last states the items record.
func lastOperations(items []sessionstore.Item) map[operation.ID]operation.Operation {
	last := map[operation.ID]operation.Operation{}
	for _, item := range items {
		if s, ok := item.Data.(sessionstore.ToolCallStatus); ok {
			for _, op := range s.Operations {
				last[op.ID] = op
			}
		}
	}

	return last
}

func finalOperation(s operation.Status) bool {
	return s == operation.StatusCompleted || s == operation.StatusFailed || s == operation.StatusCanceled
}
