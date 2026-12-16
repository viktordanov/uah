package embedded

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/viktordanov/uah-core/harness/inbox"
	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah-core/harness/operation"
	"github.com/viktordanov/uah-core/harness/session"
	"github.com/viktordanov/uah-core/harness/sessionstore"
	"github.com/viktordanov/uah-core/harness/tool"

	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/patch"
	uahsession "github.com/viktordanov/uah/internal/session"
)

// toolHistory follows the same rewind-filtered items as the context
// builder. It holds small terminal facts, never whole tool payloads. The
// startup pass in lastUsage seeds it, then the store observer adds to it.
type toolHistory struct {
	mu         sync.Mutex
	workspace  string
	calls      map[turnCall]toolStart
	counts     map[string]int
	overlap    map[marker]bool
	superseded map[marker]bool
	shells     map[operation.ID]marker
	scripted   map[operation.ID]bool
	launches   map[shellKey][]toolStart
	notes      map[string]int
	notices    []patchResult
	events     []toolEvent
	seeded     int
	built      toolBoundary
}

func newToolHistory() *toolHistory {
	return &toolHistory{
		calls: map[turnCall]toolStart{}, counts: map[string]int{}, overlap: map[marker]bool{},
		launches: map[shellKey][]toolStart{}, notes: map[string]int{},
		shells: map[operation.ID]marker{}, scripted: map[operation.ID]bool{},
	}
}

// Keep the association after exit: a command can finish after the cut
// was chosen but before the compactor saves it.
func (h *toolHistory) markScript(id operation.ID) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.scripted[id] = true
}

// A new clear can cut before an unanswered steer from the previous run.
// Even commands already finished at startup can have a result after that
// cut. Their live bridge marks are gone, so protect historical shells.
func (h *toolHistory) recordHistorical(id session.ID, item sessionstore.Item) {
	h.record(id, item)
	if status, ok := item.Data.(sessionstore.ToolCallStatus); ok {
		for _, op := range status.Operations {
			if op.Type == operation.TypeShell {
				h.markScript(op.ID)
			}
		}
	}
}

type turnCall struct {
	turn session.TurnID
	id   string
}

// marker identifies a tool call or a notification in the raw request.
// The occurrence distinguishes reused call IDs and pasted notifications.
type marker struct {
	id, note string
	n        int
}

type toolStart struct {
	compaction.Outcome

	at      marker
	waiting []operation.ID
	// Unverified until the matching typed operation succeeds.
	imagePath string
	patchCall bool
}

func anchored(at marker, outcome compaction.Outcome) toolStart {
	return toolStart{Outcome: outcome, at: at}
}

type shellKey struct{ id, ref string }

func byLaunch(start toolStart, seq uint64) int {
	return cmp.Compare(start.Started, seq)
}

type toolEvent struct {
	toolStart

	end *shellExit
}

func (h *toolHistory) record(_ session.ID, item sessionstore.Item) {
	h.mu.Lock()
	defer h.mu.Unlock()
	seq := uint64(item.Sequence)
	switch d := item.Data.(type) {
	case session.Turn:
		h.built = h.atTurn()
	case sessionstore.ModelResponse:
		for _, it := range d.Response.Output {
			call, ok := it.Data.(llm.ToolCall)
			if !ok {
				continue
			}
			h.counts[call.CallID]++
			at := marker{id: call.CallID, n: h.counts[call.CallID]}
			h.checkOverlap(at)
			start := anchored(at, compaction.Outcome{CallID: call.CallID, Started: seq})
			start.patchCall = call.Name == patch.ToolName
			if call.Name == tool.ViewImageName {
				start.imagePath = compaction.Argument(call.Arguments, "path")
			}
			key := turnCall{d.TurnID, call.CallID}
			// The coordinator schedules only the last call for each
			// (turn, ID), but the builder keeps every response entry.
			if prev, exists := h.calls[key]; exists {
				if h.superseded == nil {
					h.superseded = make(map[marker]bool)
				}
				h.superseded[prev.at] = true
			}
			h.calls[key] = start
		}
	case sessionstore.ToolCallStatus:
		h.status(d, seq)
	case inbox.Input:
		h.notification(d, seq)
	}
}

// alignDesktopTail translates the turn log's absolute occurrence numbers
// to the raw tail. A summary can move the cut between two uses of an ID.
func (h *toolHistory) alignDesktopTail(rec *compaction.Record, input []llm.Item) {
	if h == nil || len(rec.ClearedResults) == 0 || rec.Covered < 0 || rec.Covered >= len(input) {
		return
	}
	h.mu.Lock()
	superseded := maps.Clone(h.superseded)
	h.mu.Unlock()
	rec.SupersededCalls = nil
	if len(superseded) == 0 {
		return
	}
	before := map[string]int{}
	for _, item := range input[1 : 1+rec.Covered] {
		if call, ok := item.Data.(llm.ToolCall); ok {
			before[call.CallID]++
		}
	}
	rec.SupersededCalls = make(map[string]map[int]bool)
	for m := range superseded {
		if n := m.n - before[m.id]; n > 0 {
			if rec.SupersededCalls[m.id] == nil {
				rec.SupersededCalls[m.id] = map[int]bool{}
			}
			rec.SupersededCalls[m.id][n] = true
		}
	}
}

// The coordinator keys calls by turn and ID. Results on the wire
// have only an ID. If calls with that ID overlap, neither result can
// establish which side of a summary boundary its job completed on.
// A later, non-overlapping use still has a distinct occurrence.
func (h *toolHistory) checkOverlap(at marker) {
	if at.n < 2 {
		return
	}
	for k, pending := range h.calls {
		if k.id == at.id {
			h.overlap[pending.at], h.overlap[at] = true, true
		}
	}
}

// status requires a completed operation that the call actually waited
// for. Rejections, interrupted jobs and older untyped histories say
// nothing about the program's exit status.
func (h *toolHistory) status(s sessionstore.ToolCallStatus, seq uint64) {
	key := turnCall{s.TurnID, s.CallID}
	start, ok := h.calls[key]
	if !ok || seq <= start.Started {
		return
	}
	for _, op := range s.Operations {
		if op.Type == operation.TypeShell {
			h.shells[op.ID] = start.at
		}
	}
	for _, id := range s.Status.WaitingFor {
		if !slices.ContainsFunc(s.Operations, func(op operation.Operation) bool {
			return op.ID == id && terminal(op.Status)
		}) {
			start.waiting = s.Status.WaitingFor
			h.calls[key] = start
			return // the builder can still present progress for this call
		}
	}
	delete(h.calls, key)
	if start.patchCall && patchRefusal(s.Status, s.Operations) {
		h.recordNotice(start.at, s.Status.Error)
		return
	}
	op, ok := completedOperation(s)
	if s.Status.Error != "" || !ok {
		return
	}
	start.JobID, start.Sequence = string(op.ID), seq
	h.completed(start, op)
}

func completedOperation(s sessionstore.ToolCallStatus) (operation.Operation, bool) {
	if len(s.Status.WaitingFor) != 1 || len(s.Operations) != 1 {
		return operation.Operation{}, false
	}
	op := s.Operations[0]

	return op, op.ID != "" && op.ID == s.Status.WaitingFor[0] && op.Status == operation.StatusCompleted
}

// The operation's integer decodes a missing or null exit as zero.
// Only an explicit result from the shell can clear a prior failure.
func recordedExit(state []byte, code int) bool {
	var wire struct {
		Result *struct{ ExitCode *int }
	}

	return jsonv2.Unmarshal(state, &wire) == nil && wire.Result != nil &&
		wire.Result.ExitCode != nil && *wire.Result.ExitCode == code
}

func (h *toolHistory) completed(start toolStart, op operation.Operation) {
	switch op.Type {
	case operation.TypeShell:
		st, err := operation.DecodeShellState(op)
		if err != nil || st.TerminalError != "" || st.Result == nil || !recordedExit(op.State, st.Result.ExitCode) {
			return
		}
		start.Directory, start.Command = st.Input.Directory, st.Input.Command
		start.Exit = new(st.Result.ExitCode)
		if *start.Exit != 0 {
			start.Tail = compaction.FailureTail(cmp.Or(st.Result.Err, st.Result.Out))
		}
	case operation.TypeViewImage:
		st, err := operation.DecodeViewImageState(op)
		if err != nil || st.Result == nil || st.Result.Error != "" {
			return
		}
		start.Read, start.ReadAs = st.Path, h.imageAlias(start.imagePath, st.Path)
	case operation.TypeSkillUse:
		st, err := operation.DecodeSkillUse(op)
		if err != nil || st.TerminalError != "" || st.Path == "" {
			return
		}
		start.Skill = loadedSkillName(st.Content)
		if start.Skill == "" {
			return
		}
	case operation.TypeRemoteJob:
		h.remote(start, op)

		return
	default:
		return
	}
	h.events = append(h.events, toolEvent{toolStart: start})
}

// Match the ViewImage translator literally. Cleaning ".." would change
// filesystem resolution across symlinks. A hook can replace the request.
func (h *toolHistory) imageAlias(requested, actual string) string {
	path := requested
	if requested != "" && h.workspace != "" && !filepath.IsAbs(requested) {
		path = h.workspace + string(filepath.Separator) + requested
	}
	if path != actual {
		return ""
	}

	return requested
}

func (h *toolHistory) remote(start toolStart, op operation.Operation) {
	// Other jobs, notably MCP calls, may store large result bodies which
	// are irrelevant to the ledger. Only matching plan types need decoding.
	if !bytes.Contains(op.State, []byte(engine.PatchPlanType)) && !bytes.Contains(op.State, []byte(shellPlanType)) && !bytes.Contains(op.State, []byte(agentPlanType)) {
		return
	}
	st, err := operation.DecodeRemoteJobState(op)
	if err != nil || st.TerminalError != "" {
		return
	}
	switch st.Plan.Type {
	case engine.PatchPlanType:
		var plan patchPlan
		var handle engine.PatchHandle
		if json.Unmarshal(st.Plan.Data, &plan) != nil || json.Unmarshal(st.Handle, &handle) != nil {
			return
		}
		start.Directory = plan.Cwd
		for _, file := range handle.Files {
			from := plan.editPath(file.Path)
			to := from
			if file.MovePath != "" {
				to = plan.editPath(file.MovePath)
				if from != to {
					// Older handles cannot prove removal. Invalidate stale
					// labels, but count the content diff only at the target.
					start.Edits = append(start.Edits, compaction.FileChange{Path: from, Deleted: file.SourceRemoved, Uncertain: !file.SourceRemoved})
				}
			}
			start.Edits = append(start.Edits, compaction.FileChange{
				Path: to, Added: file.Added, Removed: file.Removed,
				Created: file.Op == "add", Deleted: file.Op == "delete",
			})
		}
		h.events = append(h.events, toolEvent{toolStart: start})
	case shellPlanType:
		h.shellResult(start, st)
	case agentPlanType:
		h.agentResult(start, st)
	}
}

// Use the approved target recorded before the write, never today's symlink.
func (p patchPlan) editPath(name string) string {
	path := patch.Resolve(p.Cwd, name)
	return filepath.Clean(cmp.Or(p.Targets[path], path))
}

func (h *toolHistory) notification(in inbox.Input, seq uint64) {
	if (in.Kind != inbox.InputDeveloper && in.Kind != inbox.InputExternal) || !bytes.Contains(in.Payload, []byte("_notification")) {
		return
	}
	var text string
	if json.Unmarshal(in.Payload, &text) != nil || !isToolNote(text) {
		return
	}
	m := noteMarker(h.notes, text)
	if !strings.HasPrefix(string(in.ID), uahsession.InjectedIDPrefix) {
		return
	}
	at := anchored(m, compaction.Outcome{Sequence: seq})
	if end, ok := engine.ParseShellNotification(text); ok {
		h.shellEnd(at, end)

		return
	}
	h.childResults(at, engine.NotificationFacts(text))
}

func isToolNote(text string) bool {
	return strings.HasPrefix(text, "<background_shell_notification>") || strings.HasPrefix(text, "<subagent_notification>")
}

// noteMarker avoids retaining an entire child answer just to match
// the enclosing notification to a request item.
func noteMarker(counts map[string]int, text string) marker {
	sum := sha256.Sum256([]byte(text))
	key := string(sum[:])
	counts[key]++

	return marker{note: key, n: counts[key]}
}

// resolved joins shell ends even when a short-lived shell exited before
// its launch job completed. A wait and a notification share the launch
// job ID, so the ledger counts this process only once.
func (h *toolHistory) resolved(event toolEvent) (toolStart, bool) {
	end := event.end
	if end == nil {
		return event.toolStart, true
	}
	// A restart can reuse the number, path and command. Select the most
	// recent preceding call, even if its completion followed this exit.
	starts := h.launches[shellKey{end.ID, end.Ref}]
	i, _ := slices.BinarySearchFunc(starts, event.Sequence, byLaunch)
	if i == 0 || i > 1 && starts[i-2].Started == starts[i-1].Started {
		return toolStart{}, false
	}
	start := starts[i-1]
	start.Exit, start.Sequence = end.ExitCode, event.Sequence
	if *start.Exit != 0 {
		start.Tail = end.Tail
	}

	return start, true
}

// The coordinator commits its builder and records a turn before it
// dispatches the request. Freeze the event count and outstanding calls
// there. Their state can change while a hook or a summary is running.
type toolBoundary struct {
	notices int
	events  int
	open    []marker
}

// atTurn runs under the history lock. Never reuse the previous slice:
// a compaction job can outlive the request that started it.
func (h *toolHistory) atTurn() toolBoundary {
	b := toolBoundary{events: len(h.events), notices: len(h.notices)}
	for _, call := range h.calls {
		b.open = append(b.open, call.at)
	}

	return b
}

func (h *toolHistory) boundary() toolBoundary {
	if h == nil {
		return toolBoundary{}
	}
	h.mu.Lock()
	defer h.mu.Unlock()

	return h.built
}

func (b toolBoundary) outstanding() []string {
	var ids []string
	for _, m := range b.open {
		ids = append(ids, m.id)
	}

	return ids
}

type position struct{ call, result int }

// positions finds each call's last result before elision and orphan
// detachment. Only the recorded turn can say whether it was terminal.
// A tool may print the coordinator's entire progress payload verbatim.
func positions(input []llm.Item) map[marker]position {
	found := map[marker]position{}
	calls, notes := map[string]int{}, map[string]int{}
	for i, it := range input {
		switch d := it.Data.(type) {
		case llm.ToolCall:
			calls[d.CallID]++
			found[marker{id: d.CallID, n: calls[d.CallID]}] = position{call: i}
		case llm.ToolResult:
			key := marker{id: d.CallID, n: calls[d.CallID]}
			if p, ok := found[key]; ok {
				p.result = i
				found[key] = p
			}
		case llm.Message:
			if (d.Role == llm.RoleUser || d.Role == llm.RoleDeveloper) && isToolNote(d.Text) {
				found[noteMarker(notes, d.Text)] = position{call: i, result: i}
			}
		}
	}

	return found
}

func (h *toolHistory) receipts(input []llm.Item, b toolBoundary) []compaction.Receipt {
	if h == nil || b.events == 0 {
		return nil
	}
	pos := positions(input)
	for _, m := range b.open {
		delete(pos, m)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []compaction.Receipt
	for _, event := range h.events[:b.events] {
		start, ok := h.resolved(event)
		launch, end := pos[start.at], pos[event.at]
		if !ok || h.overlap[start.at] || h.overlap[event.at] || launch.result == 0 || end.result == 0 {
			continue
		}
		out = append(out, compaction.Receipt{Call: min(launch.call, end.call), Result: max(launch.result, end.result), Outcome: start.Outcome})
	}

	return out
}
