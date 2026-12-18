// Package compaction rewrites a model request the way Codex compacts a
// thread: the user messages stay verbatim and in order (the newest 20,000
// tokens of them), and everything else before a point is replaced by one
// summary message. It holds the rewrite, the summary call over any
// llm.Adapter, the token estimates, and the compaction log; the embedded
// engine decides when to compact and emits the events. See README.md.
//
// prompt.md and summary_prefix.md in prompts/ are Codex's (rust-v0.156.1,
// codex-rs/prompts/templates/compact), Apache License 2.0, Copyright 2025
// OpenAI; see prompts/LICENSE-codex. sections.md is uah's, after Codex's.
package compaction

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/viktordanov/uah-core/harness/llm"

	"github.com/viktordanov/uah/internal/contextprep"
)

var (
	//go:embed prompts/prompt.md
	codexPromptFile string
	//go:embed prompts/sections.md
	promptFile string
	//go:embed prompts/summary_prefix.md
	prefixFile string
)

// Prompt asks the model for the handoff summary: Codex's opening and its
// points as fixed sections (Goal, Constraints, Decisions, State, Errors,
// TODOs, Next). On the owner's sessions it kept more of the failing
// commands (83% against 67%), their errors (50% against 8%), and the paths
// read (48% against 39%) than Codex's prompt, in shorter summaries.
var Prompt = strings.TrimSpace(promptFile)

// CodexPrompt is Codex's summary prompt (prompts/prompt.md), which
// compact_prompt can set again.
var CodexPrompt = strings.TrimSpace(codexPromptFile)

// Origin marks the user-role messages compaction writes (llm.Message.Origin):
// the summary, a note of a covered call's output, a remote compaction's
// placeholder and ledger, the note of the user's messages left out, and a
// kept message it shortened. Fingerprints (Hash) leave Origin out.
// They are uah's, whatever their words.
const Origin = "compaction"

// SummaryPrefix starts the message that carries the summary.
var SummaryPrefix = strings.TrimSpace(prefixFile)

// Trigger says what started a compaction.
type Trigger string

const (
	TriggerManual Trigger = "manual"
	TriggerAuto   Trigger = "auto"
	// TriggerClear is /clear: the covered items are dropped with no summary,
	// so the model starts fresh in the same session.
	TriggerClear Trigger = "clear"
)

// Verb names what the trigger does, for messages: "compaction", or "clear".
func (t Trigger) Verb() string {
	if t == TriggerClear {
		return "clear"
	}

	return "compaction"
}

// ErrMismatch means the request's history is not the one the record covers.
var ErrMismatch = errors.New("the history does not match the compaction")

// Record is one compaction. It covers the first Covered items after the
// system message of every later request the context builder produces.
type Record struct {
	Covered int `json:"covered"`
	// Shape is Shape of the covered items, which Apply checks. Hash, of the
	// items with their tool outputs, also verifies ambiguous old clears.
	Shape string `json:"shape,omitempty"`
	// Floor is how many of the covered items a /clear dropped: they are
	// left out entirely, with none of their user messages kept. A clear's
	// Floor is its Covered; a later compaction carries the floor forward.
	Floor int `json:"floor,omitempty"`
	// A deadline can replace or follow a running placeholder in the live
	// builder. Replay has only the placeholder. These fields identify a
	// clear's prefix without progress when the raw Shape does not match.
	StableCovered int    `json:"stable_covered,omitempty"`
	StableShape   string `json:"stable_shape,omitempty"`
	// MarkedProgress means the builder distinguished terminal output
	// from progress before staging the items covered by this clear.
	MarkedProgress bool `json:"marked_progress,omitempty"`
	// ResetContext identifies the last item before a clear that did not
	// create a fresh prepared context. The floor then drops the prepared
	// context too. Its stable ID lets a reopen or fork skip the same
	// preparation history, even after rewinds renumber the copied items.
	ResetContext string `json:"reset_context,omitempty"`
	// ClearID acknowledges the session request even when preparation
	// is disabled and there is no replacement baseline.
	ClearID string `json:"clear_id,omitempty"`
	// ClearBaseline acknowledges the replacement developer input once
	// the corresponding clear has made it to the compaction log.
	ClearBaseline string `json:"clear_baseline,omitempty"`
	// ClearedResults identifies calls whose late output must not turn
	// into user notes on replay. An overlapping reuse stays ambiguous.
	ClearedResults     []string `json:"cleared_results,omitempty"`
	OverlappingResults []string `json:"overlapping_results,omitempty"`
	// SupersededCalls is rebuilt from the turn log, not persisted. Entries
	// are one-based occurrences per ID in the tail after Covered.
	SupersededCalls map[string]map[int]bool `json:"-"`
	Hash            string                  `json:"hash"`
	Summary         string                  `json:"summary"`
	Trigger         Trigger                 `json:"trigger"`
	Model           string                  `json:"model,omitempty"`
	At              time.Time               `json:"at"`
	// Keep is the cap on kept user messages in tokens (0: Codex's 20,000),
	// saved with the record so what the model sees stays the same when the
	// setting changes later.
	Keep int `json:"keep,omitempty"`
	// Focus is what the user asked the summary to focus on (/compact
	// <instructions>).
	Focus string `json:"focus,omitempty"`
	// Elided are the calls whose outputs the model sees as stubs (Elide),
	// from this record's elision pass and the ones before it.
	Elided []string `json:"elided,omitempty"`
	// Deleted are the calls that the model does not see at all, the call
	// and its output (Delete): elision in ShapeDelete. Like Elided, it
	// holds this record's pass and the ones before it.
	Deleted []string `json:"deleted,omitempty"`
	// Remote is the provider's encrypted compaction item, for a remote
	// compaction (StrategyRemote): later requests send it where the summary
	// would be.
	Remote jsontext.Value `json:"remote,omitempty"`
	// Ledger is the state ledger uah generated from the covered items
	// (Ledger), sent after the summary.
	Ledger string `json:"ledger,omitempty"`
	// Notices refer to verified refusals in the covered input. They
	// contain frame lengths and digests, never a copy of the rules.
	Notices []PatchNotice `json:"patch_notices,omitempty"`
	// Pin, when positive, keeps the covered user messages oldest first
	// (Pinned) up to this many tokens, instead of Codex's newest first
	// (Kept, Keep): the hybrid strategy's pinned user words.
	Pin int `json:"pin,omitempty"`
	// Log is the hybrid strategy's summary log: one entry per stretch of
	// the raw covered history, oldest first. Summary is its rendered text.
	Log []LogEntry `json:"log,omitempty"`
	// Stats measure the compaction; records before uah measured them have
	// none.
	Stats *Stats `json:"stats,omitempty"`
}

// keepTokens is the record's cap on kept user messages.
func (r Record) keepTokens() int {
	return Settings{UserMessageMaxTokens: r.Keep}.KeepTokens()
}

// Hash fingerprints items with their tool outputs; a record from before
// Shape applies only to the history whose Hash it has. A message's Origin
// is left out: it says who wrote the message, not what the history is, and
// a record saved before messages had one still matches.
func Hash(items []llm.Item) (string, error) {
	sum := sha256.New()
	for _, item := range items {
		if ClearProgress(item) {
			item.ProviderID = ""
		}
		if m, ok := item.Data.(llm.Message); ok && m.Origin != "" {
			m.Origin = ""
			item.Data = m
		}
		b, err := json.Marshal(item)
		if err != nil {
			return "", fmt.Errorf("failed to encode a history item: %w", err)
		}
		_, _ = sum.Write(b)
		_, _ = sum.Write([]byte{'\n'})
	}

	return hex.EncodeToString(sum.Sum(nil)), nil
}

// Shape fingerprints items as Hash does, but each tool result by its call
// alone: a resumed run renders every output again from its operation, with
// the tools of the version and configuration that resume, so an output can
// change (a new format, a sandbox hint) while the history stays the same.
func Shape(items []llm.Item) (string, error) {
	shaped := make([]llm.Item, len(items))
	for i, item := range items {
		if r, ok := item.Data.(llm.ToolResult); ok {
			item.Data = llm.ToolResult{CallID: r.CallID}
		}
		shaped[i] = item
	}

	return Hash(shaped)
}

// matches reports whether covered are the items the record covers: by
// Shape, or by Hash for a record from before Shape (ErrMismatch when not).
func (r Record) matches(covered []llm.Item) error {
	want, fingerprint := r.Hash, Hash
	if r.Shape != "" {
		want, fingerprint = r.Shape, Shape
	}
	got, err := fingerprint(covered)
	if err != nil {
		return err
	}
	if got != want {
		return ErrMismatch
	}
	// Older builders could evict a completed result when a second
	// call reused its ID. Replay now retains both, so a matching ID
	// alone can put the last cleared result outside the boundary.
	// Legacy stable fingerprints could also omit terminal output.
	// Only the original, complete prefix can verify those boundaries.
	if !r.MarkedProgress && (r.StableShape != "" || r.Floor > 0 && len(repeatedCalls(covered)) > 0) {
		if hash, err := Hash(covered); err != nil || hash != r.Hash {
			return ErrMismatch
		}

		// With pending calls, a terminal result identical to a missing
		// deadline can match even the full hash. Require the structural
		// count and shape below before trusting that pending count.
		if len(r.ClearedResults) == 0 {
			return nil
		}
	}
	// A terminal result can take a missing deadline's exact slot and
	// call ID. The summary still expects that terminal result in its
	// tail. Reject it and let replay fall back to the original clear.
	if r.StableShape != "" {
		stable, _ := clearPrefix(covered, len(covered))
		if !r.matchesStable(stable) {
			return ErrMismatch
		}
	}

	return nil
}

// Coverable is how many items after input's system message a compaction
// covers: all of them except the user and developer messages at the end,
// which are new input that goes after the summary, as Codex compacts before
// recording it. Mentioned skills and task rules come with the message.
// Rewinding it must not invalidate an earlier compaction or clear.
func Coverable(input []llm.Item) int {
	return coverable(input, true)
}

func coverable(input []llm.Item, keepTaskRules bool) int {
	n := len(input) - 1
	// A late tool result can follow or split the pending messages.
	// Keep it with them, but still cover ordinary trailing results.
	for i := n; i > 0; i-- {
		item := input[i]
		m, ok := item.Data.(llm.Message)
		switch {
		case IsUserMessage(item), isMentionedSkill(item), item.Type == llm.ItemConfigurationUpdate:
			n = i - 1
		case keepTaskRules && ok && m.Role == llm.RoleDeveloper && contextprep.IsTaskUpdate(m.Text):
			n = i - 1
		case item.Type == llm.ItemToolResult:
			continue
		default:
			return n
		}
	}

	return max(n, 0)
}

// NewRecord covers the Coverable items of input with the summary.
func NewRecord(input []llm.Item, summary string, trigger Trigger, model string, at time.Time) (Record, error) {
	return NewRecordCovering(input, Coverable(input), summary, trigger, model, at)
}

// NewRecordCovering covers the first covered items after input's system
// message with the summary (see CoverableKeeping).
func NewRecordCovering(input []llm.Item, covered int, summary string, trigger Trigger, model string, at time.Time) (Record, error) {
	start := min(1, len(input))
	if covered < 0 || covered > len(input)-start {
		return Record{}, ErrMismatch
	}
	items := input[start : start+covered]
	hash, err := Hash(items)
	if err != nil {
		return Record{}, err
	}
	shape, err := Shape(items)
	if err != nil {
		return Record{}, err
	}

	return Record{Covered: covered, Shape: shape, Hash: hash, Summary: summary, Trigger: trigger, Model: model, At: at}, nil
}

// A covered range starts after the system item. Its end must fit in
// an int even before a particular history is available to check it.
func (r Record) validRange() bool {
	return r.Covered >= 0 && r.Covered < math.MaxInt && r.Floor >= 0 && r.Floor <= r.Covered
}

// Apply rewrites input, whose first item is the system message, with the
// record: the system message, the covered developer messages (Developer),
// the covered user messages that Kept keeps (up to the record's cap), or
// Pinned when the record pins them, the
// summary, and the items after the covered ones, with the elided outputs as
// stubs and the deleted calls left out. The covered configuration updates are dropped (Configured). A tool result whose call was covered
// becomes a user-role note, so no output lacks its call. A record that
// covers nothing only elides and deletes.
func Apply(input []llm.Item, rec Record) ([]llm.Item, error) {
	return rec.uniqueElisions(input).apply(input)
}

// apply rewrites the input with elisions already resolved against the
// complete request. The input may be just its covered prefix.
func (rec Record) apply(input []llm.Item) ([]llm.Item, error) {
	if !rec.validRange() {
		return nil, fmt.Errorf("%w: invalid coverage %d or floor %d", ErrMismatch, rec.Covered, rec.Floor)
	}
	if rec.Covered == 0 {
		return Delete(Elide(input, rec.Elided), rec.Deleted), nil
	}
	if rec.Covered >= len(input) {
		return nil, fmt.Errorf("%w: it covers %d items, the history has %d", ErrMismatch, rec.Covered, len(input)-1)
	}
	covered, tail := input[1:1+rec.Covered], input[1+rec.Covered:]
	if err := rec.matches(covered); err != nil {
		return nil, err
	}
	floor := rec.Floor
	contextFloor := 0
	if rec.ResetContext != "" {
		contextFloor = floor
	}
	developer := rec.developers(covered, contextFloor)
	tail = rec.AfterDevelopers(developer, tail)
	kept := rec.kept(covered[floor:])
	out := make([]llm.Item, 0, 2+len(developer)+len(kept)+len(tail))
	out = append(out, input[0])
	out = append(out, developer...)
	out = append(out, kept...)
	if rec.Floor < rec.Covered {
		out = append(out, rec.summaryItems()...)
	}

	return append(out, rec.projectTail(tail)...), nil
}

// ProjectTail applies the rules for the items after a validated covered
// prefix. A recovered prefix and a complete replay share these rules.
func ProjectTail(tail []llm.Item, rec Record) []llm.Item {
	return rec.uniqueElisions(tail).projectTail(tail)
}

func (rec Record) projectTail(tail []llm.Item) []llm.Item {
	tail = rec.afterClear(tail, nil)
	// Elision can change the trigger without advancing the clear boundary.
	if rec.ResetContext != "" && rec.Floor == rec.Covered {
		tail = LiveClearTail(tail)
	}

	return detachOrphans(Delete(Elide(tail, rec.Elided), rec.Deleted))
}

// kept are the covered user messages the record keeps: Pinned when it
// pins them, else Kept up to its cap.
func (r Record) kept(covered []llm.Item) []llm.Item {
	if r.Pin > 0 {
		return Pinned(covered, r.Pin)
	}

	return Kept(covered, r.keepTokens())
}

// summaryItems are what replaces the covered items after the kept user
// messages: the summary message; or for a remote compaction the item's
// placeholder, which the transport swaps for the item, then the ledger.
func (r Record) summaryItems() []llm.Item {
	if len(r.Remote) == 0 {
		return []llm.Item{SummaryMessage(r.SummaryText())}
	}
	out := []llm.Item{{Type: llm.ItemMessage, Data: llm.Message{Role: llm.RoleUser, Text: RemotePlaceholder(r), Origin: Origin}}}
	if r.Ledger != "" {
		out = append(out, llm.Item{Type: llm.ItemMessage, Data: llm.Message{Role: llm.RoleUser, Text: r.Ledger, Origin: Origin}})
	}

	return out
}

// RemoteMarker identifies a remote compaction's placeholder in a request
// body. It needs no escaping in JSON.
func RemoteMarker(r Record) string { return remoteMarkerPrefix + r.Hash[:min(16, len(r.Hash))] }

const remoteMarkerPrefix = "uah-remote-compaction:"

// remotePlaceholderText follows the marker in a RemotePlaceholder.
const remotePlaceholderText = "The earlier conversation was compacted by the provider into an encrypted item that this model cannot read."

// IsRemotePlaceholder reports whether the item is the message that stands
// for a remote compaction's item (RemotePlaceholder), whole: a user
// message that only starts with a marker is not.
func IsRemotePlaceholder(item llm.Item) bool {
	m, ok := item.Data.(llm.Message)
	if !ok || !IsUserMessage(item) {
		return false
	}
	marker, ok := strings.CutPrefix(m.Text, "[")
	if !ok {
		return false
	}
	marker, ok = strings.CutSuffix(marker, "] "+remotePlaceholderText)

	return ok && strings.HasPrefix(marker, remoteMarkerPrefix) && !strings.ContainsAny(marker, " []\n")
}

// RemotePlaceholder is the message that stands for a remote compaction's
// item. A provider that cannot take the item reads it as is.
func RemotePlaceholder(r Record) string {
	return "[" + RemoteMarker(r) + "] " + remotePlaceholderText
}

// RemoteItemExtra is how many more tokens a remote compaction's item
// weighs in a request than RemotePlaceholder, which the request's estimate
// prices instead: the item is about as large as the call's output
// (itemTokens).
func RemoteItemExtra(r Record, itemTokens int64) int64 {
	return itemTokens - int64(ApproxTokens(RemotePlaceholder(r)))
}

// SummaryText is what the summary message carries after the prefix: the
// summary, then the ledger.
func (r Record) SummaryText() string {
	if r.Ledger == "" {
		return r.Summary
	}

	return strings.TrimSpace(r.Summary) + "\n\n" + r.Ledger
}

// NewClear is a /clear over input: every coverable item is dropped.
func NewClear(input []llm.Item, at time.Time) (Record, error) {
	return newClear(input, at, "")
}

func newClear(input []llm.Item, at time.Time, resetContext string) (Record, error) {
	// With preparation off even a trailing update from an interrupted
	// submit belongs to the old context.
	n := coverable(input, resetContext == "")
	rec, err := NewRecordCovering(input, n, "", TriggerClear, "", at)
	rec.Floor, rec.ResetContext = rec.Covered, resetContext
	if err == nil {
		err = rec.saveClearShape(input)
	}

	return rec, err
}

// IsUserMessage reports whether the item is a user message.
func IsUserMessage(item llm.Item) bool {
	m, ok := item.Data.(llm.Message)

	return ok && item.Type == llm.ItemMessage && m.Role == llm.RoleUser
}

// SummaryMessage is the user message that carries a summary, as in Codex.
func SummaryMessage(summary string) llm.Item {
	if strings.TrimSpace(summary) == "" {
		summary = "(no summary available)"
	}

	return llm.Item{Type: llm.ItemMessage, Data: llm.Message{Role: llm.RoleUser, Text: SummaryPrefix + "\n" + summary, Origin: Origin}}
}

// detachOrphans turns each tool result whose call is not among items into a
// user-role note. items is not changed.
func detachOrphans(items []llm.Item) []llm.Item {
	calls := map[string]bool{}
	for _, item := range items {
		if c, ok := item.Data.(llm.ToolCall); ok {
			calls[c.CallID] = true
		}
	}
	out := make([]llm.Item, 0, len(items))
	for _, item := range items {
		if r, ok := item.Data.(llm.ToolResult); ok && !calls[r.CallID] {
			item = orphanNote(r)
		}
		out = append(out, item)
	}

	return out
}

// orphanNote carries the output of a tool call that the summary covers. A
// message carries text only, so an image is named, not sent.
func orphanNote(r llm.ToolResult) llm.Item {
	var text []string
	for _, o := range r.Output {
		switch o.Kind {
		case llm.ToolResultText:
			text = append(text, o.Value)
		case llm.ToolResultImage:
			text = append(text, "[image omitted]")
		}
	}

	return llm.Item{Type: llm.ItemMessage, Data: llm.Message{
		Role:   llm.RoleUser,
		Text:   fmt.Sprintf(orphanPrefix+"%s"+orphanSuffix+"%s", r.CallID, strings.Join(text, "\n")),
		Origin: Origin,
	}}
}

const (
	orphanPrefix = "Output of the earlier tool call "
	orphanSuffix = ", which the summary covers:\n"
)

// OrphanResult is the call ID and output of a note compaction wrote for a
// result whose call the summary covers (orphanNote); ok is false for any
// other message, also one with the same words that compaction did not
// write. What it returns is a tool's output: untrusted.
func OrphanResult(m llm.Message) (callID, output string, ok bool) {
	if m.Origin != Origin || m.Role != llm.RoleUser {
		return "", "", false
	}
	rest, ok := strings.CutPrefix(m.Text, orphanPrefix)
	if !ok {
		return "", "", false
	}
	callID, output, ok = strings.Cut(rest, orphanSuffix)

	return callID, output, ok
}

// CoverableKeeping is Coverable leaving the last calls tool calls, with
// the model output around them, after the summary: the covered range ends
// where the model response that made the calls-th last call starts, so no
// call is split from its output. 0 is Coverable.
func CoverableKeeping(input []llm.Item, calls int) int {
	n := Coverable(input)
	if calls <= 0 {
		return n
	}
	i, seen := n, 0 // input[1:1+i] is covered
	for i > 0 && seen < calls {
		if _, ok := input[i].Data.(llm.ToolCall); ok {
			seen++
		}
		i--
	}
	if seen < calls {
		return 0
	}
	for i > 0 && modelGenerated(input[i]) {
		i--
	}

	return i
}

// isMentionedSkill reports whether item is a skill a $mention loaded; other
// developer messages, such as a goal's steering, are not the new turn's.
func isMentionedSkill(item llm.Item) bool {
	m, ok := item.Data.(llm.Message)

	return ok && item.Type == llm.ItemMessage && mentionedSkill(m) != ""
}
