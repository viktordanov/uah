package embedded

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"strconv"
	"strings"
	"sync"

	"github.com/google/uuid"
	"github.com/viktordanov/uah-core/harness/inbox"
	"github.com/viktordanov/uah-core/harness/sessionstore"

	"github.com/viktordanov/uagent/core"

	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/contextprep"
	"github.com/viktordanov/uah/internal/instructions"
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
	mu       sync.Mutex
	opened   bool
	mode     approval.Mode
	known    map[string]string
	paths    []string
	recent   contextprep.Recent
	source   *ruleSource
	baseline string
}

// replayPrepared uses the run's existing store read. No session sidecar or
// second read is needed. A pre-fingerprint session gets one conservative
// correction for each applicable topic.
func replayPrepared(items []sessionstore.Item, cuts compaction.Cuts) *preparedState {
	state := &preparedState{known: make(map[string]string)}
	updates := &state.recent
	first := 0
	for i, item := range items {
		in, ok := item.Data.(inbox.Input)
		if !ok || in.Kind != inbox.InputDeveloper || cuts.Hides(uint64(item.Sequence)) {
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
			state.opened = true
			first = i + 1
			*updates = contextprep.Recent{}
			clear(state.known)
			if fields := strings.Split(id, ":"); tagged && len(fields) == 4 {
				state.known[contextprep.WorkspaceTopic] = fields[1]
				state.known[contextprep.SandboxTopic] = fields[2]
				state.known[contextprep.InstructionsTopic] = fields[3]
			}
		} else if tagged {
			updates.Add(text, i)
		}
	}
	for topic, i := range updates.Indices() {
		in, _ := items[i].Data.(inbox.Input)
		id := string(in.ID)
		state.known[topic] = id[strings.LastIndexByte(id, ':')+1:]
	}

	if state.opened {
		state.paths = recentPaths(items[max(first, updates.AfterDrop()):], cuts)
	}

	return state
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
