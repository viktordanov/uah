package contextusage

import (
	"crypto/sha256"
	"slices"

	"github.com/viktordanov/uah-core/harness/llm"
)

// Snapshot is the part of the last request needed for /context. Keep the
// system prompt and tool definitions to split and price on demand. The
// conversation needs only byte counts and the boundaries used by rewind.
type Snapshot struct {
	Model string
	tools []llm.Tool
	input []contribution
}

type contribution struct {
	category string
	bytes    int
	system   string
	// Only user messages and the developer rules preceding them can
	// establish a rewind boundary. Do not retain their contents.
	boundary [sha256.Size]byte
}

// Measure preserves one entry per input, including uncounted items, so a
// rewind cannot match two messages that were never adjacent.
func Measure(req llm.Request) Snapshot {
	input := make([]contribution, len(req.Input))
	for i, item := range req.Input {
		input[i] = measure(item)
	}

	return Snapshot{Model: req.Model.ID, tools: req.Tools, input: input}
}

func measure(item llm.Item) contribution {
	switch d := item.Data.(type) {
	case llm.Message:
		if item.Type != llm.ItemMessage {
			return contribution{}
		}
		switch d.Role {
		case llm.RoleSystem:
			return contribution{category: SystemPrompt, system: d.Text}
		case llm.RoleDeveloper:
			return contribution{category: SystemPrompt, bytes: len(d.Text), boundary: sha256.Sum256([]byte(d.Text))}
		case llm.RoleUser:
			return contribution{category: UserMessages, bytes: len(d.Text), boundary: sha256.Sum256([]byte(d.Text))}
		case llm.RoleAssistant:
			return contribution{category: Assistant, bytes: len(d.Text)}
		}
	case llm.ToolCall:
		return contribution{category: ToolResults, bytes: len(d.Name) + len(d.Arguments)}
	case llm.ToolResult:
		var n int
		for _, o := range d.Output {
			n += len(o.Value)
		}

		return contribution{category: ToolResults, bytes: n}
	case llm.Reasoning:
		n := len(d.Raw)
		for _, text := range d.Summary {
			n += len(text)
		}

		return contribution{category: Assistant, bytes: n}
	}

	return contribution{}
}

// Before removes the last n user messages and the scoped rules immediately
// before the first of them. A compacted or unrelated request might not have
// that suffix. In that case the caller must discard the snapshot.
func (s Snapshot) Before(n int, first string, rules []string) (Snapshot, bool) {
	at := len(s.input)
	for at > 0 && n > 0 {
		at--
		if s.input[at].category == UserMessages {
			n--
		}
	}
	if n != 0 || at == len(s.input) || s.input[at].boundary != sha256.Sum256([]byte(first)) {
		return Snapshot{}, false
	}
	for _, rule := range slices.Backward(rules) {
		at--
		if at < 0 || s.input[at].category != SystemPrompt || s.input[at].boundary != sha256.Sum256([]byte(rule)) {
			return Snapshot{}, false
		}
	}
	s.input = slices.Clone(s.input[:at])

	return s, true
}
