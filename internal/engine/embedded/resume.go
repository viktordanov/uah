package embedded

import (
	"bytes"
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
	"slices"
	"strings"

	"github.com/viktordanov/uah-core/harness/contextbuilder"
	"github.com/viktordanov/uah-core/harness/coordinator"
	"github.com/viktordanov/uah-core/harness/inbox"
	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah-core/harness/session"
	"github.com/viktordanov/uah-core/harness/sessionstore"
	"github.com/viktordanov/uah-core/harness/sessionstore/localfile"
	"github.com/viktordanov/uah-core/harness/tool"
	"github.com/viktordanov/uah-core/run/core"
	"github.com/viktordanov/uah-core/run/harness"

	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/mcp"
	"github.com/viktordanov/uah/internal/patch"
)

// A checkpoint is disposable. The session, compactions (including any
// ledger and provider item), goals and image files keep their normal
// owners. Bind the projected input to the exact durable compaction log.
const resumeVersion = "uah-7:" // older cached tool results lack progress provenance

type resumeData struct {
	Recovery coordinator.Recovery
	Routing  turnTail
	Visible  int // projected items after the freshly built system message
	Prefix   int // Visible plus any covered configuration update for routing
	Groups   map[string]harness.OperationGroup
	Metadata []sessionstore.Item
	Reasoned compaction.Reasoned
	Fork     *forkProjection
	Recent   taskIndex
	Servers  string // digest of the names that could select resources instead of task paths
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
func (b backend) PrepareCheckpoint(ctx context.Context, req core.Request, dir string) harness.Checkpoint {
	// A child must know which terminal facts it inherited even if it
	// never compacts again. Restore its observer from the entire log.
	start, _ := ctx.Value(startKey{}).(startValue)
	// Desktop clears also need full turn identities, including calls
	// made before this run that may share IDs with a later steer.
	if start.opts.Subagent || isSubagent(req.SessionID) || b.e.cfg.ComputerUse {
		return harness.Checkpoint{}
	}
	seed := readPrefix(ctx, dir, req.SessionID)
	if seed == nil || seed.Servers != taskServerKey(b.e.cfg.taskServers()) {
		return harness.Checkpoint{}
	}
	cp := seed.Checkpoint
	groups := seed.Groups
	seed.Groups = nil

	return harness.Checkpoint{File: cp.File, Offset: cp.Cursor.Offset, Groups: groups, Data: seed}
}

func readPrefix(ctx context.Context, dir, id string) *restoredPrefix {
	return readPrefixFor(ctx, dir, id, false)
}

func readPrefixFor(ctx context.Context, dir, id string, fork bool) *restoredPrefix {
	if id == "" || filepath.Base(id) != id {
		return nil
	}
	snapshot, key := summarySnapshot(dir, id)
	// An ineligible summary needs a complete fork. Avoid hashing the
	// entire parent just to discover the checkpoint has no fork plan.
	if key == "" || fork && !canProjectSummary(snapshot, true) {
		return nil
	}
	store, err := localfile.New(dir)
	if err != nil {
		return nil
	}
	cp, err := store.ReadCheckpoint(ctx, session.ID(id), key)
	if err != nil || !fork && !canProjectSummary(snapshot, false) {
		return nil
	}

	return decodePrefix(cp, key)
}

func decodePrefix(cp *localfile.Checkpoint, key string) *restoredPrefix {
	seed := &restoredPrefix{Checkpoint: cp, key: key}
	if json.Unmarshal(cp.Data, &seed.resumeData) != nil || seed.Groups == nil ||
		seed.Recovery.After != cp.Cursor.Sequence || seed.Recovery.Turn.ID != cp.Cursor.TurnID ||
		seed.Visible < 0 || seed.Prefix < seed.Visible || seed.Prefix > len(seed.Recovery.Input) || openTool(&seed.Recovery, mcp.ComputerTool) {
		return nil
	}
	cp.Data = nil

	return seed
}

// A projected checkpoint drops turn boundaries needed by cleared desktop
// calls. Ordinary resumes only inspect the record after finding a checkpoint.
// Both resume and fork still validate the complete log against its digest.
func canProjectSummary(snapshot compaction.LogSnapshot, fork bool) bool {
	data := bytes.TrimSpace(snapshot)
	last := compaction.LogSnapshot(data[bytes.LastIndexByte(data, '\n')+1:])
	records, _, err := last.Records()

	if err != nil || len(records) != 1 || len(records[0].ClearedResults) != 0 {
		return false
	}

	return !fork || forkSummaryEligible(records[0])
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
	log           *logStore
	tools         tool.Registry
	servers       []string
	desktopBridge bool
}

func (s replaySource) reconstruct(ctx context.Context, items []sessionstore.Item) (*coordinator.Recovery, error) {
	return coordinator.Reconstruct(ctx, items, &progressBuilder{Builder: contextbuilder.NewBuilder()}, s.tools)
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
		if s.desktopBridge && openTool(recovery, tool.BashName) {
			// Even a shell that has not yet used the bridge could do so
			// after this checkpoint. Keep the original call for a later clear.
			return nil, compaction.ErrMismatch
		}
		data, err := prepareResume(recovery, *rec, items, s.servers...)
		if err != nil {
			return nil, err
		}
		data.keepMetadata(items, records)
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

func openTool(recovery *coordinator.Recovery, name string) bool {
	for _, pending := range recovery.Calls {
		if pending.Call.Name == name {
			return true
		}
	}

	return false
}

func prepareResume(recovery *coordinator.Recovery, rec compaction.Record, items []sessionstore.Item, servers ...string) (resumeData, error) {
	if rec.Covered <= 0 || rec.Covered > len(recovery.Input) || len(rec.ClearedResults) != 0 || openTool(recovery, mcp.ComputerTool) {
		return resumeData{}, compaction.ErrMismatch
	}
	covered := recovery.Input[:rec.Covered]
	// Projecting a covered call with a hidden ID would make its next
	// reuse invisible to the tail's elision and usage checks.
	if hidden := rec.Hidden(); len(hidden) > 0 {
		for _, it := range covered {
			if call, ok := it.Data.(llm.ToolCall); ok && slices.Contains(hidden, call.CallID) {
				return resumeData{}, compaction.ErrMismatch
			}
		}
	}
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
	data.Servers = taskServerKey(servers)
	data.Recent, err = indexTasks(items, servers...)
	if err != nil {
		return resumeData{}, err
	}

	return data, nil
}

func resetBoundaries(records []compaction.Record) map[string]bool {
	boundaries := map[string]bool{}
	for _, rec := range records {
		if rec.ResetContext != "" {
			boundaries[rec.ResetContext] = true
		}
	}

	return boundaries
}

func startsActiveClear(id inbox.ID) bool {
	return strings.HasPrefix(string(id), preparedID+liveBaseline+activeBaseline) ||
		strings.HasPrefix(string(id), preparedID+clearBaseline+liveBaseline+activeBaseline)
}

// keepDeveloperUpdate retains the evidence for a clear and reports
// whether the next response must also be kept.
func keepDeveloperUpdate(keep map[int]bool, items []sessionstore.Item, i, last int, id inbox.ID) bool {
	keep[i] = true
	// Older idle markers rely on the adjacent opening settings.
	if i > 0 && clearRequestID(string(id)) == "" && idleClear(items, i, string(id)) {
		keep[i-1] = true
	}
	// A clear while the provider was responding needs the answers
	// on either side to decide whether a steer superseded it.
	if startsActiveClear(id) {
		keep[last] = true
		return true
	}

	return false
}

// Keep the exact identities and order of prepared updates, refused
// patches and clears. Repeating the same developer text after an
// eviction can have a different meaning. The final turn ends the range
// where a retry is allowed to borrow a previously recorded wake.
func (d *resumeData) keepMetadata(items []sessionstore.Item, records []compaction.Record) {
	boundaries := resetBoundaries(records)
	var tasks discoveryTasks
	var activeClear bool
	first, last, tools := -1, -1, -1
	turn, answered := -1, -1
	keep := map[int]bool{len(items) - 1: true}
	for i, item := range items {
		switch v := item.Data.(type) {
		case session.Turn:
			turn = i
		case inbox.Input:
			// A report or a submission with discovery disabled can still
			// supersede the response that would finish an active clear.
			if v.Kind == inbox.InputExternal && activeClear {
				keep[i] = true
			}
			if v.Kind == inbox.InputDeveloper && keepDeveloperUpdate(keep, items, i, last, v.ID) {
				activeClear = true
			}
			if v.Kind == inbox.InputControl {
				disabled := tasks.disabled
				tasks.observe(i, v)
				if tasks.disabled != disabled || projectArchiveControl(v) {
					keep[i] = true
				}
				if first < 0 && firstEffort(items[i:i+1]) != "" {
					first = i
				}
			}
		case sessionstore.ToolCallStatus:
			if patchRefusal(v.Status, v.Operations) {
				keep[i] = true
			}
		case sessionstore.ModelResponse:
			last, answered = i, turn
			d.Reasoned.Add(v.Response.Output, v.Response.Usage)
			if _, known := compaction.ReportedToolTokens(v.Response.Usage); known {
				tools = i
			}
			if activeClear || boundaries[contextBoundary(item)] || slices.ContainsFunc(v.Response.Output, isPatchCall) {
				keep[i] = true
				activeClear = false
			}
		}
	}
	keep[first], keep[last], keep[tools] = true, true, true
	// pendingClear needs the turn before the last answer as well as
	// the final requesting turn. The two need not be adjacent.
	keep[answered] = true
	d.appendMetadata(items, keep, last)
}

func (d *resumeData) appendMetadata(items []sessionstore.Item, keep map[int]bool, last int) {
	for i, item := range items {
		// Clear recovery needs every surviving input ID, even when its
		// attached text is ineligible for instruction discovery.
		if in, ok := item.Data.(inbox.Input); ok && in.Kind == inbox.InputExternal {
			if _, indexed := d.Recent[item.Sequence]; !indexed && i <= last && !keep[i] {
				continue
			}

			item.Data = inbox.Input{Kind: in.Kind, ID: in.ID}
		} else if !keep[i] {
			continue
		}
		if r, ok := item.Data.(sessionstore.ModelResponse); ok {
			r.Response = metadataResponse(r.Response)
			item.Data = r
		}
		d.Metadata = append(d.Metadata, item)
	}
}

func isPatchCall(item llm.Item) bool {
	call, ok := item.Data.(llm.ToolCall)
	return ok && call.Name == patch.ToolName
}

// Replay needs the refusal's matching call, never its original patch body.
func metadataResponse(r llm.Response) llm.Response {
	out := llm.Response{Usage: r.Usage}
	for _, item := range r.Output {
		if isPatchCall(item) {
			call, _ := item.Data.(llm.ToolCall)
			item.Data = llm.ToolCall{CallID: call.CallID, Name: call.Name}
			out.Output = append(out.Output, item)
		}
	}

	return out
}
