package compaction

import (
	"slices"
	"strings"

	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah/internal/patch"
)

// Outcome is evidence from a terminal operation, never from stdout or
// the model's requested arguments. Started and Sequence are the session
// item sequences at submission and completion. A nil Exit is unknown.
type Outcome struct {
	CallID string `json:"call_id"`
	JobID  string `json:"job_id"`
	// A child binds a success to the failures it actually resolved.
	// Its arrival in the parent cannot date the start of the command.
	Resolves     string   `json:"resolves,omitempty"`
	AlsoResolves []string `json:"also_resolves,omitempty"`

	Started   uint64       `json:"started"`
	Sequence  uint64       `json:"sequence"`
	Directory string       `json:"directory,omitempty"`
	Command   string       `json:"command,omitempty"`
	Exit      *int         `json:"exit,omitempty"`
	Tail      string       `json:"tail,omitempty"`
	Edits     []FileChange `json:"edits,omitempty"`
	// Parent receipt order cannot establish the order of child edits.
	FromChild bool   `json:"-"`
	Read      string `json:"-"`
	ReadAs    string `json:"-"` // spelling in the confirmed ViewImage call
	Skill     string `json:"-"`
	AgentID   string `json:"-"`
	Nickname  string `json:"-"`
	Closed    string `json:"-"`
}

// FailureTail bounds the diagnostic before the journal keeps it. The
// exit status is always a separate field.
func FailureTail(s string) string {
	return strings.Clone(clipStart(strings.TrimSpace(s), ledgerTailBytes))
}

// Receipt attaches a confirmed outcome to its call and its final result
// in the raw builder request (index zero is the system message). A shell
// can finish many turns later, in a wait result or a notification.
type Receipt struct {
	Outcome

	Call, Result int
}

// ExtractFacts folds covered outcomes in session order. A transcript
// without terminal operations establishes mentions, never exit status.
func ExtractFacts(items []llm.Item, outcomes ...Outcome) Facts {
	// Without receipts only an unambiguous call ID can prove which
	// image mention the result confirmed.
	var at map[string]receiptPosition
	if slices.ContainsFunc(outcomes, func(o Outcome) bool { return o.ReadAs != "" }) {
		calls := map[string]int{}
		for i, item := range items {
			if call, ok := item.Data.(llm.ToolCall); ok {
				if calls[call.CallID] == 0 {
					calls[call.CallID] = i + 1
				} else {
					calls[call.CallID] = -1
				}
			}
		}
		at = map[string]receiptPosition{}
		for _, o := range outcomes {
			at[o.JobID] = receiptPosition{call: calls[o.CallID]}
		}
	}

	return extractFacts(items, outcomes, at)
}

// One-based positions within the covered slice, after the last clear.
type receiptPosition struct{ call, result int }

func extractFacts(items []llm.Item, outcomes []Outcome, at map[string]receiptPosition) Facts {
	var f Facts
	var loads []skillLoad
	seen := map[string]bool{}
	commands := foldCommands(outcomes)
	agents := map[string]string{}
	reads := map[int]string{}
	uncertain := map[string]bool{}
	for _, o := range outcomes {
		if o.CallID == "" || o.JobID == "" || seen[o.JobID] {
			continue
		}
		seen[o.JobID] = true
		if commands.failed(o) {
			f.Failing = append(f.Failing, FailedCommand{Command: o.Command, Directory: o.Directory, Exit: *o.Exit, Tail: o.Tail})
		}
		for _, edit := range o.Edits {
			// A saved ledger can be reused after a workspace change
			// before the next compaction. Preserve the approved target.
			edit.Path = patch.Resolve(o.Directory, edit.Path)
			if o.FromChild || edit.Uncertain {
				uncertain[edit.Path] = true
			}
			f.edit(edit)
		}
		if path := strings.TrimSpace(o.Read); path != "" {
			f.Read = appendNew(f.Read, path)
			if i := at[o.JobID].call; i > 0 && i <= len(items) {
				if call, ok := items[i-1].Data.(llm.ToolCall); ok && call.CallID == o.CallID {
					reads[i] = o.ReadAs
				}
			}
		}
		if o.Skill != "" {
			loads = append(loads, skillLoad{at: at[o.JobID].result, name: o.Skill, call: o.CallID})
		}
		if o.AgentID != "" {
			label := agents[o.AgentID]
			if label == "" {
				label = o.AgentID
				if o.Nickname != "" {
					label += " (" + o.Nickname + ")"
				}
				agents[o.AgentID] = label
			}
			f.Agents = appendNew(f.Agents, label)
		}
		if o.Closed != "" {
			f.Agents = slices.DeleteFunc(f.Agents, func(s string) bool { return s == agents[o.Closed] })
		}
	}
	f.Skills = orderedSkills(items, append(f.mentions(items, reads), loads...))
	f.markUncertain(uncertain)
	f.Mentioned = slices.DeleteFunc(f.Mentioned, func(p string) bool {
		return slices.ContainsFunc(f.Changed, func(c FileChange) bool { return c.Path == p })
	})

	return f
}

// Collect path mentions and skill bodies supplied in developer inputs.
func (f *Facts) mentions(items []llm.Item, reads map[int]string) []skillLoad {
	var loads []skillLoad
	for i, item := range items {
		switch d := item.Data.(type) {
		case llm.ToolCall:
			switch d.Name {
			case toolBash:
				f.Mentioned = appendNew(f.Mentioned, PathsIn(Argument(d.Arguments, "command"))...)
			case toolViewImage:
				if path := Argument(d.Arguments, "path"); path != reads[i+1] {
					f.Mentioned = appendNew(f.Mentioned, path)
				}
			}
		case llm.Message:
			if name := mentionedSkill(d); name != "" {
				loads = append(loads, skillLoad{at: i + 1, name: name})
			}
		}
	}

	return loads
}

// Reports from different runs can arrive in either order. Count
// observed changes, but never infer final state from a child wait.
func (f *Facts) markUncertain(uncertain map[string]bool) {
	for i, change := range f.Changed {
		if uncertain[change.Path] {
			f.Changed[i].Created, f.Changed[i].Deleted = false, false
		}
	}
}

type commandKey struct{ dir, command string }

func (o Outcome) command() commandKey { return commandKey{o.Directory, o.Command} }

// Two jobs can fail independently even with identical arguments. The
// command and directory narrow the candidates, the job ID distinguishes
// them. Keep only the times needed to prove that a rerun came later.
type failedJob struct{ started, sequence uint64 }

// A wait can deliver a later generation's rerun before the outbox
// delivers its original failure. Match the link in either order.
type resolutionKey struct {
	command commandKey
	failure string
}

type linkedRerun struct {
	job               string
	started, sequence uint64
	fromChild         bool
}

func (r linkedRerun) confirms(f failedJob) bool {
	// Child timestamps are receipt positions. The child's own Handoff
	// already proved the order for the jobs it explicitly named.
	sameBatch := f.sequence == r.sequence && f.started == f.sequence && r.started == r.sequence

	return f.sequence != 0 && (r.fromChild || r.started > f.sequence || sameBatch)
}

type commandHistory struct {
	early      map[resolutionKey]linkedRerun
	pending    map[commandKey]map[string]failedJob
	resolvedBy map[string]string // failed job ID to the first successful rerun
	seen       map[string]bool
}

func newCommandHistory() commandHistory {
	return commandHistory{
		early:      map[resolutionKey]linkedRerun{},
		pending:    map[commandKey]map[string]failedJob{},
		resolvedBy: map[string]string{},
		seen:       map[string]bool{},
	}
}

func foldCommands(outcomes []Outcome) commandHistory {
	h := newCommandHistory()
	for _, o := range outcomes {
		h.add(o)
	}

	return h
}

func (h commandHistory) failed(o Outcome) bool {
	_, ok := h.pending[o.command()][o.JobID]

	return ok
}

// add returns true for a new resolution, including a verified link
// whose failure has yet to arrive. Elision must keep both receipts.
func (h commandHistory) add(o Outcome) bool {
	if o.JobID == "" || o.CallID == "" || h.seen[o.JobID] {
		return false
	}
	h.seen[o.JobID] = true
	if o.Exit == nil || strings.TrimSpace(o.Command) == "" {
		return false
	}
	key := o.command()
	if *o.Exit != 0 {
		failure := failedJob{o.Started, o.Sequence}
		link := resolutionKey{key, o.JobID}
		if rerun, ok := h.early[link]; ok {
			delete(h.early, link)
			if rerun.confirms(failure) {
				h.resolvedBy[o.JobID] = rerun.job
				return false
			}
		}
		if h.pending[key] == nil {
			h.pending[key] = map[string]failedJob{}
		}
		h.pending[key][o.JobID] = failure

		return false
	}

	return h.resolve(o, h.pending[key])
}

func (h commandHistory) resolve(o Outcome, pending map[string]failedJob) bool {
	if o.Directory == "" || o.Started == 0 || o.Sequence < o.Started {
		return false
	}
	if o.Resolves != "" {
		linked := h.link(o, pending, o.Resolves)
		for _, id := range o.AlsoResolves {
			if h.link(o, pending, id) {
				linked = true
			}
		}

		return linked
	}
	if o.FromChild || len(o.AlsoResolves) != 0 {
		return false
	}
	// A local rerun has a known start relative to every failure.
	before := len(pending)
	for id, f := range pending {
		if f.sequence != 0 && o.Started > f.sequence {
			delete(pending, id)
			h.resolvedBy[id] = o.JobID
		}
	}

	return len(pending) < before
}

func (h commandHistory) link(o Outcome, pending map[string]failedJob, id string) bool {
	rerun := linkedRerun{o.JobID, o.Started, o.Sequence, o.FromChild}
	if f, ok := pending[id]; ok {
		if !rerun.confirms(f) {
			return false
		}
		delete(pending, id)
		h.resolvedBy[id] = o.JobID

		return true
	}
	key := resolutionKey{o.command(), id}
	if id == "" || h.seen[id] || h.early[key].job != "" {
		return false
	}
	h.early[key] = rerun

	return true
}

func (f *Facts) edit(change FileChange) {
	i := slices.IndexFunc(f.Changed, func(c FileChange) bool { return c.Path == change.Path })
	if i >= 0 {
		old := f.Changed[i]
		change.Added += old.Added
		change.Removed += old.Removed
		if !change.Deleted && !change.Created {
			change.Created = old.Created
		}
		f.Changed = slices.Delete(f.Changed, i, i+1)
	}
	f.Changed = append(f.Changed, change)
}

// Handoff selects new edits, unresolved failures, and explicit successful
// reruns that resolve a failure inherited from an earlier run. A routine
// successful command need not be repeated in the parent's input.
func Handoff(outcomes []Outcome, seeded int) []Outcome {
	h := foldCommands(outcomes)
	links := map[string][]string{}
	seen := map[string]bool{}
	var out []Outcome
	for i, o := range outcomes {
		if o.CallID == "" || o.JobID == "" || seen[o.JobID] {
			continue
		}
		seen[o.JobID] = true
		if i < seeded {
			// Link only failures the parent could already know about.
			// Source order also makes multi-job handoffs deterministic.
			if rerun := h.resolvedBy[o.JobID]; rerun != "" {
				links[rerun] = append(links[rerun], o.JobID)
			}
			continue
		}
		if ids := links[o.JobID]; len(ids) > 0 {
			o.Resolves, o.AlsoResolves = ids[0], nil
			if len(ids) > 1 {
				o.AlsoResolves = ids[1:]
			}
		} else if len(o.Edits) == 0 && !h.failed(o) {
			continue
		}
		out = append(out, o)
	}

	return out
}

// keepResults marks evidence unavailable for elision. A shell start and
// the later wait that reports its exit are distinct calls.
func (r Request) keepResults(skip []string) []string {
	skip = append(skip, r.Outstanding...)
	for _, notice := range r.Notices {
		if notice.Call > 0 && notice.Call < len(r.Input) {
			if call, ok := r.Input[notice.Call].Data.(llm.ToolCall); ok {
				skip = append(skip, call.CallID)
			}
		}
	}
	for id := range repeatedCalls(r.Input) {
		skip = append(skip, id)
	}
	history := newCommandHistory()
	for _, v := range r.Receipts {
		resolution := history.add(v.Outcome)
		if !resolution && (v.Exit == nil || *v.Exit == 0) && len(v.Edits) == 0 {
			continue
		}
		if v.Call > 0 && v.Call < len(r.Input) {
			if call, ok := r.Input[v.Call].Data.(llm.ToolCall); ok {
				skip = append(skip, call.CallID)
			}
		}
		if v.Result > 0 && v.Result < len(r.Input) {
			if result, ok := r.Input[v.Result].Data.(llm.ToolResult); ok {
				skip = append(skip, result.CallID)
			}
		}
	}

	return skip
}

// ledger rebuilds from the raw prefix on every compaction. A prior
// summary cannot invent facts, drop failures or double-count an edit.
func (r Request) ledger(rec Record, tokens int) string {
	items := r.Input[1+rec.Floor : 1+rec.Covered]
	if r.Historical {
		return HistoricalLedger(items, rec.Focus, tokens)
	}
	var outcomes []Outcome
	// Waits and notifications may deliver a job more than once.
	// An earlier receipt below the floor still owns the job ID.
	at := map[string]receiptPosition{}
	for _, v := range r.Receipts {
		if v.JobID != "" && v.CallID != "" && v.Call > 0 && v.Result > 0 && v.Result <= rec.Floor {
			at[v.JobID] = receiptPosition{}
		}
	}
	for _, v := range r.Receipts {
		if _, seen := at[v.JobID]; seen || v.JobID == "" || v.CallID == "" {
			continue
		}
		if v.Call > rec.Floor && v.Result > rec.Floor && v.Call <= rec.Covered && v.Result <= rec.Covered {
			outcomes = append(outcomes, v.Outcome)
			at[v.JobID] = receiptPosition{v.Call - rec.Floor, v.Result - rec.Floor}
		}
	}

	return liveLedger(extractFacts(items, outcomes, at), rec.Focus, tokens)
}
