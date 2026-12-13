package compaction

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/viktordanov/uah-core/harness/llm"

	"github.com/viktordanov/uah/internal/contextprep"
	"github.com/viktordanov/uah/internal/patch"
)

// PatchNotice locates a complete, validated patch refusal in the raw
// request, whose system message has index zero. A result's rendered text
// may change on replay even when the record's shape still matches.
type PatchNotice struct {
	Source string `json:"source"`
	Call   int    `json:"call"`
	Result int    `json:"result"`
	Hash   string `json:"hash"`
	Sizes  []int  `json:"sizes"`
}

// Digest binds the exact rendered result and its frame boundaries to
// the typed refusal. Reframing a rule can change the topics it sets.
func (n PatchNotice) Digest(text string) string {
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "%s/%v/%s", n.Source, n.Sizes, text)

	return hex.EncodeToString(h.Sum(nil))
}

func (n PatchNotice) rules(covered []llm.Item) []llm.Item {
	if n.Call <= 0 || n.Call >= n.Result || n.Result > len(covered) {
		return nil
	}
	call, ok := covered[n.Call-1].Data.(llm.ToolCall)
	if !ok || call.Name != patch.ToolName || call.CallID == "" {
		return nil
	}
	r, ok := covered[n.Result-1].Data.(llm.ToolResult)
	if !ok || r.CallID != call.CallID || len(r.Output) != 1 || r.Output[0].Kind != llm.ToolResultText || n.Digest(r.Output[0].Value) != n.Hash {
		return nil
	}

	return n.frames(r.Output[0].Value)
}

// The original frame lengths keep embedded tags and blank lines inside
// their rule. Reject the entire notice on a partial or invalid frame.
func (n PatchNotice) frames(text string) []llm.Item {
	_, rest, found := strings.Cut(text, "\n\n")
	var out []llm.Item
	for _, size := range n.Sizes {
		if !found || size <= 0 || size > len(rest) {
			return nil
		}
		value := rest[:size]
		topic := contextprep.Topic(value)
		if value == contextprep.WithdrawRules() || topic != contextprep.InstructionsTopic && !strings.HasPrefix(topic, contextprep.DirectoryPrefix) {
			return nil
		}
		out = append(out, llm.Item{Type: llm.ItemMessage, Data: llm.Message{Role: llm.RoleDeveloper, Text: value}})
		rest, found = strings.CutPrefix(rest[size:], "\n\n")
	}
	if rest != "" || found {
		return nil
	}

	return out
}

// Only the developer projection changes. No change to covered item counts,
// hashes or tool calls. Keep the same topic and eviction order as replay.
func (r Record) developers(covered []llm.Item, floor int) []llm.Item {
	if len(r.Notices) == 0 {
		return developerAfter(covered, floor)
	}
	at := make(map[int]PatchNotice, len(r.Notices))
	for _, n := range r.Notices {
		at[n.Result] = n
	}
	var messages []llm.Item
	before, reset := 0, floor
	for i, item := range covered {
		if m, ok := item.Data.(llm.Message); ok && m.Role == llm.RoleDeveloper {
			messages = append(messages, item)
			if i < floor {
				before++
			}
			if contextprep.IsPrepared(m.Text) || m.Text == contextprep.WithdrawRules() {
				reset = max(reset, i+1)
			}
		}
		if n, ok := at[i+1]; ok && n.Call > reset {
			messages = append(messages, n.rules(covered)...)
		}
	}

	return developerAfter(messages, before)
}

// AfterDevelopers avoids repeating a directory correction prepared for
// the pending submit just before the summary made the identical refusal
// durable. Only the leading task updates are eligible. After another
// change, or a new turn, the very same text can be a real correction.
func (r Record) AfterDevelopers(visible, tail []llm.Item) []llm.Item {
	if len(r.Notices) == 0 || len(tail) == 0 {
		return tail
	}
	known := map[string]string{}
	for _, item := range visible {
		m, ok := item.Data.(llm.Message)
		if ok && m.Role == llm.RoleDeveloper && contextprep.IsTaskUpdate(m.Text) {
			known[contextprep.Topic(m.Text)] = m.Text
		}
	}
	var out []llm.Item
	next := 0
	for i, item := range tail {
		if item.Type == llm.ItemConfigurationUpdate || isMentionedSkill(item) {
			continue
		}
		m, ok := item.Data.(llm.Message)
		if !ok || m.Role != llm.RoleDeveloper || !contextprep.IsTaskUpdate(m.Text) {
			break
		}
		topic := contextprep.Topic(m.Text)
		if known[topic] == m.Text {
			if out == nil {
				out = make([]llm.Item, 0, len(tail)-1)
			}
			out = append(out, tail[next:i]...)
			next = i + 1
		}
		delete(known, topic)
	}
	if next == 0 {
		return tail
	}

	return append(out, tail[next:]...)
}
