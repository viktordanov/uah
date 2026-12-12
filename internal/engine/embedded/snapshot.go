package embedded

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/google/uuid"
	"github.com/viktordanov/uah-core/harness/inbox"
	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah-core/harness/sessionstore"

	"github.com/viktordanov/uagent/core"

	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/contextprep"
	"github.com/viktordanov/uah/internal/instructions"
	"github.com/viktordanov/uah/internal/patch"
)

// Store small fingerprints with the developer input they describe. The
// runner treats input IDs as opaque and sends only the text to the model.
// This way copying a fork, interrupting a write, and hiding a range on
// rewind all move the fingerprints with the corresponding messages.
const preparedID = "uah-context-v1:"

func fingerprint(text string) string {
	digest := sha256.Sum256([]byte(text))

	return hex.EncodeToString(digest[:12])
}

func contextMessage(text string, fingerprints ...string) core.UserInput {
	return core.UserInput{
		ID:   preparedID + uuid.NewString() + ":" + strings.Join(fingerprints, ":"),
		Text: text,
		Role: core.RoleDeveloper,
	}
}

// preparedState remembers the context visible before a submit. known
// contains only the latest fingerprints retained by a compaction. The
// workspace baseline lets the patch gate verify rules already in the
// host prompt before any correction was needed.
type preparedState struct {
	mu     sync.Mutex
	opened bool
	modes  preparedModes
	known  map[string]string
	// Retain the last trusted project correction separately from the
	// active scope cache. A clear can need it if a refresh fails.
	lastProject ruleUpdate
	// Only the latest complete refusal for each active directory.
	// An unreadable refresh may need to promote it before compaction.
	patchDirectories map[string]ruleUpdate
	// A compacted prefix can omit an older rule while an uncompacted
	// request still includes it. Keep only a directory hash, until a
	// removal or a fresh baseline cancels that earlier instruction.
	delivered map[[sha256.Size]byte]struct{}
	paths     []string
	recent    contextprep.Recent
	source    *ruleSource
	baseline  string
}

// replayPrepared uses the run's existing store read. No session sidecar or
// second read is needed. A pre-fingerprint session gets one conservative
// correction for each applicable topic.
func replayPrepared(items []sessionstore.Item, cuts compaction.Cuts) *preparedState {
	state := &preparedState{known: make(map[string]string)}
	updates := &state.recent
	first := 0
	for i, item := range items {
		if cuts.Hides(uint64(item.Sequence)) {
			continue
		}
		if status, ok := item.Data.(sessionstore.ToolCallStatus); ok {
			for _, rule := range patchNotices(items[first:i], status, cuts) {
				state.recordPatch(rule, i)
			}
			continue
		}
		in, ok := item.Data.(inbox.Input)
		if !ok || in.Kind != inbox.InputDeveloper {
			continue
		}
		id, tagged := strings.CutPrefix(string(in.ID), preparedID)
		if !tagged && state.opened {
			continue
		}
		var text string
		if json.Unmarshal(in.Payload, &text) != nil {
			continue
		}
		if contextprep.IsPrepared(text) {
			state.replayBaseline(id, tagged)
			first = i + 1
		} else if tagged {
			state.recordUpdate(text, storedVersion(item), i)
			if text == contextprep.WithdrawRules() {
				first = i + 1 // a late result cannot restore a withdrawn call
			}
		}
	}
	for topic, i := range updates.Indices() {
		state.known[topic] = storedVersion(items[i])
	}

	if state.opened && state.known[contextprep.InstructionsTopic] != omittedRulesVersion {
		state.paths = recentPaths(items[max(first, updates.AfterDrop()):], cuts)
	}

	return state
}

// A missing project digest means the baseline alone did not supply
// the instructions. Keep the prior correction until a replacement lands.
func (s *preparedState) replayBaseline(id string, tagged bool) {
	s.opened = true
	clear(s.known)
	clear(s.delivered)
	clear(s.patchDirectories)
	fields := strings.Split(id, ":")
	valid := tagged && len(fields) == 4
	s.recent = contextprep.NewRecent(valid && fields[3] == omittedRulesVersion)
	if !valid {
		s.lastProject = ruleUpdate{}
		return
	}
	s.known[contextprep.WorkspaceTopic] = fields[1]
	s.known[contextprep.SandboxTopic] = fields[2]
	s.known[contextprep.InstructionsTopic] = fields[3]
	if fields[3] != "" {
		s.lastProject = ruleUpdate{}
	}
}

// recordPatch holds the rule text only until a durable correction or
// eviction. Clone its frame so one small scope cannot pin a large result.
func (s *preparedState) recordPatch(rule ruleUpdate, index int) {
	rule.text, rule.version = strings.Clone(rule.text), strings.Clone(rule.version)
	s.recordUpdate(rule.text, rule.version, index)
	topic := contextprep.Topic(rule.text)
	s.known[topic] = refreshAfterPatch
	if strings.HasPrefix(topic, contextprep.DirectoryPrefix) {
		if s.patchDirectories == nil {
			s.patchDirectories = make(map[string]ruleUpdate)
		}
		s.patchDirectories[topic] = rule
	}
}

// recordUpdate is shared by replay and live inputs. Keep the expensive
// source versions and active refresh work bounded by Recent. A digest
// alone can tell whether a later absence needs an explicit correction.
func (s *preparedState) recordUpdate(text, version string, index int) {
	topic := contextprep.Topic(text)
	delete(s.patchDirectories, topic)
	if text == contextprep.WithdrawRules() {
		clear(s.delivered)
		s.paths = nil
		s.lastProject = ruleUpdate{}
	} else if topic == contextprep.InstructionsTopic {
		// A validated patch notice has no submit-time project digest.
		// Recheck its rendered version once the workspace is readable.
		if version == "" {
			version = fingerprint(text)
		}
		s.lastProject = ruleUpdate{text: text, version: version}
	}
	if dir, ok := strings.CutPrefix(topic, contextprep.DirectoryPrefix); ok {
		key := sha256.Sum256([]byte(dir))
		if text == directoryUpdate(instructions.Rule{Directory: dir}) {
			delete(s.delivered, key)
		} else {
			if s.delivered == nil {
				s.delivered = make(map[[sha256.Size]byte]struct{})
			}
			s.delivered[key] = struct{}{}
		}
	}
	for _, topic := range s.recent.Add(text, index) {
		delete(s.known, topic)
		delete(s.patchDirectories, topic)
		s.paths = nil
	}
}

func (s *preparedState) deliveredRule(dir string) bool {
	_, ok := s.delivered[sha256.Sum256([]byte(dir))]

	return ok
}

// A patch refusal is temporary evidence in a tool result. Reconcile
// its topics once into durable developer messages on the next submit,
// even if an earlier rule has since come back into force.
const refreshAfterPatch = "refresh after patch"

func storedVersion(item sessionstore.Item) string {
	in, ok := item.Data.(inbox.Input)
	if !ok {
		return refreshAfterPatch
	}
	id := string(in.ID)

	return id[strings.LastIndexByte(id, ':')+1:]
}

// Only consider a complete refusal from apply_patch on the same turn.
// A pasted copy or another tool's identical error has no effect.
func patchNotices(before []sessionstore.Item, status sessionstore.ToolCallStatus, cuts compaction.Cuts) ruleUpdates {
	if status.CallID == "" || status.TurnID == "" || !patchRefusal(status.Status, status.Operations) {
		return nil
	}
	for _, previous := range slices.Backward(before) {
		r, ok := previous.Data.(sessionstore.ModelResponse)
		if !ok || r.TurnID != status.TurnID || cuts.Hides(uint64(previous.Sequence)) {
			continue
		}
		for _, item := range r.Response.Output {
			if call, ok := item.Data.(llm.ToolCall); ok && call.Name == patch.ToolName && call.CallID == status.CallID {
				_, updates := decodeNotice(status.Status.Error)

				return updates
			}
		}

		break
	}

	return nil
}

// A directory need not have contained instructions when first mentioned.
// Reuse recent task text so an empty check needs no model message or
// sidecar. Bound both the number of inputs and the bytes decoded.
func recentPaths(items []sessionstore.Item, cuts compaction.Cuts) []string {
	var paths []string
	remaining, inputs := 1<<20, 128
	for i := len(items) - 1; i >= 0 && inputs > 0 && len(paths) < 128; i-- {
		item := items[i]
		in, ok := item.Data.(inbox.Input)
		if !ok || in.Kind != inbox.InputExternal || cuts.Hides(uint64(item.Sequence)) {
			continue
		}
		inputs--
		if len(in.Payload) > remaining {
			continue
		}
		remaining -= len(in.Payload)
		var text string
		if json.Unmarshal(in.Payload, &text) == nil {
			paths = append(paths, taskPaths([]core.UserInput{{Text: text}})...)
		}
	}

	return paths[:min(len(paths), 128)]
}

// change records one topic only when a new message is going to be sent.
func (s *preparedState) change(messages []core.UserInput, topic, sum, text string) []core.UserInput {
	if sum == s.known[topic] {
		return messages
	}
	s.known[topic] = sum

	return append(messages, contextMessage(text, sum))
}

// directoryVersion travels in the developer input's opaque ID. Bind
// the complete source digest and bytes shown to the exact rendered text.
// A missing file still gets an ordinary deletion notice.
func directoryVersion(rule instructions.Rule, text string) string {
	rendered := fingerprint(text)
	if rule.File == "" {
		return rendered
	}

	return rule.Version + "." + strconv.Itoa(len(rule.Text)) + "." + rendered
}

// coversRule accepts a more complete rendering of the same source. A
// smaller display budget later must not replace it or pause a patch.
func coversRule(known, current string) bool {
	if known == current {
		return true
	}
	before, a, ok := strings.Cut(known, ".")
	after, b, _ := strings.Cut(current, ".")
	if !ok || before != after || b == "" {
		return false
	}
	a, _, _ = strings.Cut(a, ".")
	b, _, _ = strings.Cut(b, ".")
	n, err := strconv.Atoi(a)
	m, other := strconv.Atoi(b)

	return err == nil && other == nil && n >= m
}

// shown returns a directory version only for the corresponding message
// in the actual model request, never just because it is in the store.
func (s *preparedState) shown(topic, text string) string {
	rendered := fingerprint(text)
	s.mu.Lock()
	defer s.mu.Unlock()
	if id := s.known[topic]; strings.HasSuffix(id, "."+rendered) {
		return id
	}

	return rendered
}
