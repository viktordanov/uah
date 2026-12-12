package compaction

import (
	"slices"
	"strings"

	"github.com/viktordanov/uah-core/harness/llm"
)

// Outcome is evidence from a terminal operation, never from stdout or
// the model's requested arguments. Started and Sequence are the session
// item sequences at submission and completion. A nil Exit is unknown.
type Outcome struct {
	CallID string `json:"call_id"`
	JobID  string `json:"job_id"`
	// Resolves binds a child success to the failure that preceded it.
	// Its arrival in the parent cannot date the start of the command.
	Resolves  string       `json:"resolves,omitempty"`
	Started   uint64       `json:"started"`
	Sequence  uint64       `json:"sequence"`
	Directory string       `json:"directory,omitempty"`
	Command   string       `json:"command,omitempty"`
	Exit      *int         `json:"exit,omitempty"`
	Tail      string       `json:"tail,omitempty"`
	Edits     []FileChange `json:"edits,omitempty"`
	Read      string       `json:"-"`
	ReadAs    string       `json:"-"` // spelling in the confirmed ViewImage call
	Skill     string       `json:"-"`
	AgentID   string       `json:"-"`
	Nickname  string       `json:"-"`
	Closed    string       `json:"-"`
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
	var f Facts
	for _, item := range items {
		switch d := item.Data.(type) {
		case llm.ToolCall:
			switch d.Name {
			case toolBash:
				f.Mentioned = appendNew(f.Mentioned, PathsIn(Argument(d.Arguments, "command"))...)
			case toolViewImage:
				f.Mentioned = appendNew(f.Mentioned, Argument(d.Arguments, "path"))
			}
		case llm.Message:
			f.Skills = appendNew(f.Skills, mentionedSkill(d))
		}
	}
	seen := map[string]bool{}
	commands := latestCommands(outcomes)
	agents := map[string]string{}
	readPaths := map[string]bool{}
	for _, o := range outcomes {
		if o.CallID == "" || o.JobID == "" || seen[o.JobID] {
			continue
		}
		seen[o.JobID] = true
		if o.Exit != nil && *o.Exit != 0 && commands[o.command()].JobID == o.JobID {
			f.Failing = append(f.Failing, FailedCommand{Command: o.Command, Directory: o.Directory, Exit: *o.Exit, Tail: o.Tail})
		}
		for _, edit := range o.Edits {
			f.edit(edit)
		}
		if path := strings.TrimSpace(o.Read); path != "" {
			f.Read = appendNew(f.Read, path)
			readPaths[path] = true
			if alias := strings.TrimSpace(o.ReadAs); alias != "" {
				readPaths[alias] = true
			}
		}
		f.Skills = appendNew(f.Skills, o.Skill)
		if o.AgentID != "" {
			agents[o.AgentID] = o.AgentID + " (" + o.Nickname + ")"
			f.Agents = appendNew(f.Agents, agents[o.AgentID])
		}
		if o.Closed != "" {
			f.Agents = slices.DeleteFunc(f.Agents, func(s string) bool { return s == agents[o.Closed] })
		}
	}
	f.Mentioned = slices.DeleteFunc(f.Mentioned, func(p string) bool {
		return readPaths[p] || slices.ContainsFunc(f.Changed, func(c FileChange) bool { return c.Path == p })
	})

	return f
}

type commandKey struct{ dir, command string }

func (o Outcome) command() commandKey { return commandKey{o.Directory, o.Command} }

type commandHistory struct {
	latest map[commandKey]Outcome
	seen   map[string]bool
}

func newCommandHistory() commandHistory {
	return commandHistory{latest: map[commandKey]Outcome{}, seen: map[string]bool{}}
}

func latestCommands(outcomes []Outcome) map[commandKey]Outcome {
	history := newCommandHistory()
	for _, o := range outcomes {
		history.add(o)
	}

	return history.latest
}

// add returns true only for the first successful rerun that resolves
// an outstanding failure. Elision and summaries use the same test.
func (h commandHistory) add(o Outcome) bool {
	if o.Exit == nil || o.JobID == "" || o.CallID == "" || h.seen[o.JobID] || strings.TrimSpace(o.Command) == "" {
		return false
	}
	h.seen[o.JobID] = true
	key := o.command()
	if *o.Exit != 0 {
		h.latest[key] = o

		return false
	}
	previous, ok := h.latest[key]
	if !ok || *previous.Exit == 0 || !o.resolves(previous) {
		return false
	}
	h.latest[key] = o

	return true
}

func (o Outcome) resolves(previous Outcome) bool {
	if o.Directory == "" || previous.Sequence == 0 || o.Sequence < o.Started {
		return false
	}
	if o.Resolves != "" {
		// The child's own Handoff already verified the order. Both
		// records may have arrived in a single wait or notification.
		sameBatch := previous.Sequence == o.Sequence && previous.Started == previous.Sequence && o.Started == o.Sequence

		return o.Resolves == previous.JobID && (o.Started > previous.Sequence || sameBatch)
	}

	return o.Started > previous.Sequence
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
	latest, prior := latestCommands(outcomes), latestCommands(outcomes[:seeded])
	var out []Outcome
	for _, o := range outcomes[seeded:] {
		key := o.command()
		earlier, known := prior[key]
		if len(o.Edits) > 0 {
			out = append(out, o)
			continue
		}
		if o.Exit == nil || latest[key].JobID != o.JobID {
			continue
		}
		if *o.Exit == 0 {
			if !known || *earlier.Exit == 0 {
				continue
			}
			o.Resolves = earlier.JobID
		}
		out = append(out, o)
	}

	return out
}

// keepResults marks evidence unavailable for elision. A shell start and
// the later wait that reports its exit are distinct calls.
func (r Request) keepResults(skip []string) []string {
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
	for _, v := range r.Receipts {
		if v.Call > rec.Floor && v.Result > rec.Floor && v.Call <= rec.Covered && v.Result <= rec.Covered {
			outcomes = append(outcomes, v.Outcome)
		}
	}

	return LedgerWithin(items, rec.Focus, tokens, outcomes...)
}
