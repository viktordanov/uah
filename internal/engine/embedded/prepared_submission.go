package embedded

import (
	"bytes"
	"encoding/json/v2"
	"strings"
	"unicode/utf8"

	"github.com/viktordanov/uah-core/harness/inbox"

	"github.com/viktordanov/uah/internal/mcp"
	"github.com/viktordanov/uah/internal/session"
)

const replayTaskBytes = 1 << 20

// One decoded byte can occupy six bytes in a JSON string. Allow room
// for the quotes and a following separator. A hook count can include
// an attached resource, so limit the proof work even for that case.
const maxReplayProbe = 6*replayTaskBytes + 256

// replaySubmission charges only complete, decoded user text. A task
// too large for the remaining budget leaves room for older short tasks.
// Never parse a partial word, hook delimiter, resource link or image tag.
func replaySubmission(in inbox.Input, remaining int, servers ...string) (string, int) {
	id, raw := string(in.ID), in.Payload
	if remaining <= 0 || in.Kind != inbox.InputExternal || !session.DiscoverPaths(id) {
		return "", 0
	}
	if session.IsGoalTurn(id) {
		// A template surrounds the task. Its first line and byte count
		// say nothing about the objective's cost.
		var text string
		if len(raw) > maxReplayProbe || json.Unmarshal(raw, &text) != nil {
			return "", 0
		}

		user, _ := mcp.PathText(session.TaskText(id, text), servers)

		return fitSubmission(user, len(text), remaining)
	}
	// Neither a JSON escape nor a line boundary occurs in these bytes.
	// An oversized first line cannot yield a shorter nonempty task.
	remaining = min(remaining, replayTaskBytes)
	if len(raw) > remaining+2 && bytes.IndexByte(raw[1:remaining+2], '\\') < 0 {
		return "", 0
	}
	bound, limited := session.SubmissionBytes(id)
	if limited && (bound <= 0 || bound > min(len(raw)-2, maxReplayProbe)) {
		return "", 0
	}
	limit := min(len(raw), maxReplayProbe)
	for size := min(limit, max(256, bound+4)); ; size = min(limit, 2*size) {
		prefix, ok := replayPrefix(raw, size)
		if !ok {
			return "", 0
		}
		if size == len(raw) || limited && len(prefix) >= bound+2 {
			user, _ := mcp.PathText(session.UserText(id, prefix), servers)
			return fitSubmission(user, len(prefix), remaining)
		}
		if !limited {
			// A partial final paragraph could end exactly at a closing
			// bracket or image tag. Keep it open. Only an unambiguous
			// earlier resource boundary can finish a partial probe.
			if user, attached := mcp.PathText(prefix+".", servers); attached {
				return fitSubmission(user, len(prefix), remaining)
			}
		}
		if size == limit {
			return "", 0
		}
	}
}

func fitSubmission(user string, decoded, remaining int) (string, int) {
	if len(user) > remaining {
		return "", 0
	}

	if len(user) < decoded {
		user = strings.Clone(user) // a path must not pin the attached output
	}

	return user, len(user)
}

// The journal already verified each JSON value. A bounded probe can
// end inside a rune, an escape or even a UTF-16 surrogate pair. Let
// the JSON decoder choose a valid end within the last encoded rune.
func replayPrefix(raw []byte, size int) (string, bool) {
	var text string
	if size == len(raw) {
		err := json.Unmarshal(raw, &text)
		return text, err == nil
	}
	if raw[0] != '"' || raw[len(raw)-1] != '"' {
		return "", false
	}
	part := bytes.Clone(raw[:size+1])
	for end := size; end > size-12; end-- {
		if !utf8.RuneStart(raw[end]) {
			continue
		}
		part[end] = '"'
		if json.Unmarshal(part[:end+1], &text) == nil {
			return text, true
		}
	}

	return "", false
}
