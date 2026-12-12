package embedded

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"strings"
	"sync"

	"github.com/google/uuid"
	"github.com/viktordanov/uah-core/harness/inbox"
	"github.com/viktordanov/uah-core/harness/sessionstore"

	"github.com/viktordanov/uagent/core"

	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/contextprep"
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
	source   *ruleSource
	baseline string
}

// replayPrepared uses the run's existing store read. No session sidecar or
// second read is needed. A pre-fingerprint session gets one conservative
// correction for each applicable topic.
func replayPrepared(items []sessionstore.Item, cuts compaction.Cuts) *preparedState {
	state := &preparedState{known: make(map[string]string)}
	var updates contextprep.Recent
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
			updates = contextprep.Recent{}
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

	return state
}

// change records one topic only when a new message is going to be sent.
func (s *preparedState) change(messages []core.UserInput, topic, sum, text string) []core.UserInput {
	if sum == s.known[topic] {
		return messages
	}
	s.known[topic] = sum

	return append(messages, contextMessage(text, sum))
}
