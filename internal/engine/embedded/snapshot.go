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

	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/contextprep"
	"github.com/viktordanov/uah/internal/instructions"
	"github.com/viktordanov/uah/internal/patch"
)

// Store small fingerprints with the developer input they describe. The
// runner treats input IDs as opaque and sends only the text to the model.
// This way copying a fork, interrupting a write, and hiding a range on
// rewind all move the fingerprints with the corresponding messages.
const (
	preparedID   = contextprep.MessageIDPrefix
	liveBaseline = "live-"
)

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
	mu        sync.Mutex
	opened    bool
	modes     preparedModes
	pending   pendingScopes
	known     map[string]string
	recovered *recoveredScopes // pending task spellings and any pre-clear fallback for the first refresh
	// Retain the last trusted project correction separately from the
	// active scope cache. A clear can need it if a refresh fails.
	lastProject ruleUpdate
	archive     *projectArchive
	// Recent bounds the text held for each active directory. It can
	// survive a failed refresh during a clear or after a patch refusal.
	directoryRules map[string]ruleUpdate
	// A compacted prefix can omit an older rule while an uncompacted
	// request still includes it. Keep its exact version by directory
	// hash until a removal or a fresh baseline cancels that instruction.
	delivered map[[sha256.Size]byte]string
	paths     []string
	recent    contextprep.Recent
	source    *ruleSource
	baseline  string
	draft     *steerChanges // on a worker until it starts a replacement baseline
}

// Keep the directory identity distinct from the checkout digest.
// Changing Git branches keeps earlier mentions in the same workspace.
func (s *preparedState) workspaceKey(path string) string {
	if s.source != nil {
		return fingerprint(s.source.Workspace + "\x00" + s.source.Project.WorkspaceID)
	}

	return fingerprint(canonicalPath(path) + "\x00" + instructions.Scope{}.Bind(path).WorkspaceID)
}

func (s *preparedState) changedWorkspace(root string) bool {
	if !s.opened || s.recent.Omitted() {
		return false
	}
	previous, _, tagged := strings.Cut(s.known[contextprep.WorkspaceTopic], ".")
	if tagged {
		return previous != root
	}
	// Older digests cannot establish where a relative mention was made.
	return len(s.paths) != 0 || len(s.delivered) != 0 || s.lastProject.text != ""
}

// replayPrepared uses the run's existing store read. No session sidecar or
// second read is needed. A pre-fingerprint session gets one conservative
// correction for each applicable topic.
func replayPrepared(items []sessionstore.Item, cuts compaction.Cuts) *preparedState {
	return replayWithClear(items, cuts, nil, nil, nil)
}

func replayWithClear(items []sessionstore.Item, cuts compaction.Cuts, source *ruleSource, recovery *liveClear, cached taskIndex) *preparedState {
	state := &preparedState{known: make(map[string]string), source: source}
	updates := &state.recent
	var tasks discoveryTasks
	var held recoveredScopes
	first, pathsFrom := 0, 0
	for i, item := range items {
		if cuts.Hides(uint64(item.Sequence)) {
			continue
		}
		if item.Kind == sessionstore.ItemModelResponse {
			// An answer before the next steer completes the active task.
			// A steer before the answer clears provisional in observe.
			held = recoveredScopes{}
			tasks.afterResponse = i + 1
			pathsFrom = max(pathsFrom, tasks.provisional)
			tasks.provisional = 0
			continue
		}
		if status, ok := item.Data.(sessionstore.ToolCallStatus); ok {
			for _, rule := range patchNotices(items[first:i], status, cuts) {
				state.recordPatch(rule, i)
			}
			continue
		}
		in, ok := item.Data.(inbox.Input)
		if !ok {
			continue
		}
		if in.Kind != inbox.InputDeveloper {
			tasks.observeReplay(state, i, in)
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
			first, pathsFrom = i+1, tasks.baseline(items, id, i+1)
			if source != nil && recovery != nil {
				held.baseline(state, id, i, pathsFrom, tasks.afterResponse)
			}
			state.replayBaseline(id, tagged)
			state.archive = tasks.takeArchive(string(in.ID))
		} else if tagged {
			state.recordUpdate(text, storedVersion(item), i)
			if contextprep.Topic(text) == contextprep.WorkspaceTopic {
				// A later baseline in this same replay must compare against
				// the most recent checkout, not the initial one.
				state.known[contextprep.WorkspaceTopic] = storedVersion(item)
			}
			if text == contextprep.WithdrawRules() {
				held = recoveredScopes{}
				first, pathsFrom = i+1, i+1 // a late result cannot restore a withdrawn call
			}
		}
	}
	for topic, i := range updates.Indices() {
		state.known[topic] = storedVersion(items[i])
	}

	if state.opened && !updates.Omitted() {
		tasks.restorePaths(state, items, max(pathsFrom, updates.AfterDrop()), held, cached)
	}

	return state
}

// A missing project digest means the baseline alone did not supply
// the instructions. Keep the prior correction until a replacement lands.
func (s *preparedState) replayBaseline(id string, tagged bool) {
	fields := strings.Split(id, ":")
	valid := tagged && len(fields) == 4
	if valid {
		key, _, _ := strings.Cut(fields[1], ".")
		if s.changedWorkspace(key) {
			s.lastProject = ruleUpdate{}
		}
	}
	// An idle separator from a run without preparation carries no
	// workspace facts. Re-enabling preparation needs a real baseline.
	s.opened = !strings.HasPrefix(id, clearBaseline+idleBaseline+bareBaseline)
	clear(s.known)
	clear(s.delivered)
	clear(s.directoryRules)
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
	if _, ok := s.directoryRules[topic]; ok {
		s.directoryRules[topic] = rule
	}
	s.known[topic] = refreshRequired
}

// recordUpdate is shared by replay and live inputs. Recent bounds
// the retained text and active refresh work. A version alone can verify
// a still-visible rule or tell when a deletion needs a correction.
func (s *preparedState) recordUpdate(text, version string, index int) {
	topic := contextprep.Topic(text)
	if strings.HasPrefix(topic, contextprep.DirectoryPrefix) {
		if s.directoryRules == nil {
			s.directoryRules = make(map[string]ruleUpdate)
		}
		s.directoryRules[topic] = ruleUpdate{text: text, version: version}
	}
	if topic == contextprep.InstructionsTopic {
		s.archive = nil
	}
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
	if dir, ok := strings.CutPrefix(topic, contextprep.DirectoryPrefix); ok && s.draft == nil {
		key := sha256.Sum256([]byte(dir))
		if text == directoryUpdate(instructions.Rule{Directory: dir}) {
			delete(s.delivered, key)
		} else {
			if s.delivered == nil {
				s.delivered = make(map[[sha256.Size]byte]string)
			}
			s.delivered[key] = strings.Clone(version)
		}
	}
	for _, topic := range s.recent.Add(text, index) {
		delete(s.known, topic)
		delete(s.directoryRules, topic)
		s.paths = nil
	}
}

func (s *preparedState) deliveredRule(dir string) bool {
	// A single steer checks each directory once. Consult individual
	// prior digests without copying the whole session's set.
	if s.draft != nil {
		s = s.draft.base
		s.mu.Lock()
		defer s.mu.Unlock()
	}
	_, ok := s.delivered[sha256.Sum256([]byte(dir))]

	return ok
}

// A patch refusal or an instruction carried across a live clear must
// be rechecked and published once as a durable developer message.
const refreshRequired = "refresh required"

func storedVersion(item sessionstore.Item) string {
	in, ok := item.Data.(inbox.Input)
	if !ok {
		return refreshRequired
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
				source := patchSource(status.CallID, status.Status.Error)
				for i := range updates {
					updates[i].source = source
				}

				return updates
			}
		}

		break
	}

	return nil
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
	id := s.known[topic]
	if dir, ok := strings.CutPrefix(topic, contextprep.DirectoryPrefix); ok && id == "" {
		id = s.delivered[sha256.Sum256([]byte(dir))]
	}
	if strings.HasSuffix(id, "."+rendered) {
		return id
	}

	return rendered
}
