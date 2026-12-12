package embedded

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/viktordanov/uagent/core"
	"github.com/viktordanov/uagent/harness"
	"github.com/viktordanov/uah-core/harness/contextbuilder"
	"github.com/viktordanov/uah-core/harness/coordinator"
	"github.com/viktordanov/uah-core/harness/inbox"
	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah-core/harness/session"
	"github.com/viktordanov/uah-core/harness/sessionstore"
	"github.com/viktordanov/uah-core/harness/sessionstore/localfile"
	"github.com/viktordanov/uah-core/harness/tool"

	"github.com/viktordanov/uah/internal/compaction"
)

// A checkpoint is disposable. The session, compactions (including any
// ledger and provider item), goals and image files keep their normal
// owners. Bind the projected input to the exact durable compaction log.
const resumeVersion = "uah-2:"

type resumeData struct {
	Recovery coordinator.Recovery
	Routing  turnTail
	Visible  int // projected items after the freshly built system message
	Prefix   int // Visible plus any covered configuration update for routing
	Groups   map[string]harness.OperationGroup
	Metadata []sessionstore.Item
	Reasoned compaction.Reasoned
	Fork     *forkProjection
	Recent   []recentInput
	Active   activeRecords
}

type restoredPrefix struct {
	*localfile.Checkpoint
	resumeData

	key    string
	active []sessionstore.Item
}

// Keep the host's checkpoint input under the same 8 MiB cap as
// localfile. Ordinary replay still accepts longer compaction histories.
const maxSummaryBytes = 8 << 20

func noRewind(dir, id string) bool {
	// Even a torn rewind or a dangling link takes the ordinary path.
	_, err := os.Lstat(filepath.Join(dir, id+".rewind.jsonl"))

	return errors.Is(err, fs.ErrNotExist)
}

func summarySnapshot(dir, id string) (compaction.LogSnapshot, string) {
	data, err := compaction.OpenLog(dir, id).Snapshot(maxSummaryBytes)
	if err != nil || !noRewind(dir, id) {
		return nil, ""
	}
	sum := sha256.Sum256(data)

	return data, resumeVersion + hex.EncodeToString(sum[:])
}

func summaryKey(dir, id string) string {
	_, key := summarySnapshot(dir, id)

	return key
}

// Check the bytes we actually decode. A later load of the same path
// could describe a different summary or a newly rewound session.
func summaryRecords(dir, id, expected string) ([]compaction.Record, string, error) {
	snapshot, key := summarySnapshot(dir, id)
	if key == "" || expected != "" && key != expected {
		return nil, "", compaction.ErrMismatch
	}
	records, bad, err := snapshot.Records()
	if err != nil || bad != 0 || len(records) == 0 || !noRewind(dir, id) {
		return nil, "", compaction.ErrMismatch
	}
	last := &records[len(records)-1]
	if last.Covered <= 0 || last.Hash == "" || last.Shape == "" {
		return nil, "", compaction.ErrMismatch
	}

	return records, key, nil
}

// PrepareCheckpoint runs under the harness session lock. Both the
// operation scan and the coordinator fall back on any validation failure.
func (backend) PrepareCheckpoint(ctx context.Context, req core.Request, dir string) harness.Checkpoint {
	seed := readPrefix(ctx, dir, req.SessionID)
	if seed == nil {
		return harness.Checkpoint{}
	}
	cp := seed.Checkpoint
	groups := seed.Groups
	seed.Groups = nil

	return harness.Checkpoint{File: cp.File, Offset: cp.Cursor.Offset, Groups: groups, Data: seed}
}

func readPrefix(ctx context.Context, dir, id string) *restoredPrefix {
	if id == "" || filepath.Base(id) != id {
		return nil
	}
	key := summaryKey(dir, id)
	if key == "" {
		return nil
	}
	store, err := localfile.New(dir)
	if err != nil {
		return nil
	}
	cp, err := store.ReadCheckpoint(ctx, session.ID(id), key)
	if err != nil {
		return nil
	}
	seed := &restoredPrefix{Checkpoint: cp, key: key}
	if json.Unmarshal(cp.Data, &seed.resumeData) != nil || seed.Groups == nil ||
		seed.Recovery.After != cp.Cursor.Sequence || seed.Recovery.Turn.ID != cp.Cursor.TurnID ||
		seed.Visible < 0 || seed.Prefix < seed.Visible || seed.Prefix > len(seed.Recovery.Input) {
		return nil
	}
	cp.Data = nil

	return seed
}

// The cursor belongs to the turn that requested a summary. Capturing it
// before dispatch leaves a steer, a new turn and any late operation
// updates in the tail even if the request itself gets canceled.
type requestCursor struct{}

func (l *logStore) bindCursor(ctx context.Context, id session.TurnID) context.Context {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.err != nil || l.head.last != id {
		return ctx
	}
	return context.WithValue(ctx, requestCursor{}, localfile.Cursor{Offset: l.size, Sequence: l.head.seq, TurnID: id})
}

// replaySource also reopens the authoritative prefix when a later
// compaction needs to choose a new boundary.
type replaySource struct {
	log   *logStore
	tools tool.Registry
}

func (s replaySource) reconstruct(ctx context.Context, items []sessionstore.Item) (*coordinator.Recovery, error) {
	return coordinator.Reconstruct(ctx, items, contextbuilder.NewBuilder(), s.tools)
}

func (s replaySource) save(ctx context.Context, cursor localfile.Cursor) error {
	dir, id := filepath.Dir(s.log.path), string(s.log.id)
	records, key, err := summaryRecords(dir, id, "")
	if err != nil {
		return nil
	}
	rec := &records[len(records)-1]

	return s.log.SaveCheckpoint(ctx, s.log.id, cursor, key, func(items []sessionstore.Item) (jsontext.Value, error) {
		recovery, err := s.reconstruct(ctx, items)
		if err != nil {
			return nil, err
		}
		data, err := prepareResume(recovery, *rec, items)
		if err != nil {
			return nil, err
		}
		data.Fork = s.makeForkProjection(ctx, data, *rec, items)
		if err := s.indexActive(ctx, &data, items); err != nil {
			return nil, err
		}
		data.Groups, err = harness.SnapshotGroups(s.log.path, cursor.Offset)
		if err != nil {
			return nil, err
		}

		return json.Marshal(data)
	})
}

func prepareResume(recovery *coordinator.Recovery, rec compaction.Record, items []sessionstore.Item) (resumeData, error) {
	if rec.Covered <= 0 || rec.Covered > len(recovery.Input) {
		return resumeData{}, compaction.ErrMismatch
	}
	covered := recovery.Input[:rec.Covered]
	// Apply only the covered part. Tail elision, deletion and orphaned
	// output handling still run together with all future messages.
	view, err := compaction.Apply(append([]llm.Item{{}}, covered...), rec)
	if err != nil {
		return resumeData{}, fmt.Errorf("validate saved compaction: %w", err)
	}
	data := resumeData{Visible: len(view) - 1, Recovery: *recovery, Reasoned: compaction.Reasoned{}}
	data.Routing = turnTail{}.after(covered)
	input := view[1:]
	if effort := compaction.Configured(covered); effort != "" {
		input = append(input, llm.Item{Type: llm.ItemConfigurationUpdate, Data: llm.ConfigurationUpdate{ReasoningEffort: effort}})
	}
	data.Prefix = len(input)
	input = append(input, recovery.Input[rec.Covered:]...)
	data.Recovery.Input = input
	data.Recent = recentPositions(items)
	data.keepMetadata(items)

	return data, nil
}

// keepMetadata preserves inbox identities for prepared context, the first
// effort and the last token counts needed before the coordinator starts.
// Large response outputs and operation payloads stay in the log.
func (d *resumeData) keepMetadata(items []sessionstore.Item) {
	developers := map[string]int{}
	for _, item := range d.Recovery.Input {
		if msg, ok := item.Data.(llm.Message); ok && msg.Role == llm.RoleDeveloper {
			developers[msg.Text] = -1
		}
	}
	first, last, tools := -1, -1, -1
	for i, it := range items {
		switch value := it.Data.(type) {
		case inbox.Input:
			switch value.Kind {
			case inbox.InputControl:
				if first < 0 && firstEffort(items[i:i+1]) != "" {
					first = i
				}
			case inbox.InputDeveloper:
				var text string
				if json.Unmarshal(value.Payload, &text) == nil {
					if _, ok := developers[text]; ok {
						developers[text] = i
					}
				}
			}
		case sessionstore.ModelResponse:
			last = i
			d.Reasoned.Add(value.Response.Output, value.Response.Usage)
			if _, known := compaction.ReportedToolTokens(value.Response.Usage); known {
				tools = i
			}
		}
	}
	keep := map[int]bool{first: true, last: true, tools: true}
	for _, i := range developers {
		keep[i] = true
	}
	for i, item := range items {
		if !keep[i] {
			continue
		}
		if r, ok := item.Data.(sessionstore.ModelResponse); ok {
			r.Response = llm.Response{Usage: r.Response.Usage}
			item.Data = r
		}
		d.Metadata = append(d.Metadata, item)
	}
}
