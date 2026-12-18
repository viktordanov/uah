package compaction

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/viktordanov/uah-core/harness/llm"

	"github.com/viktordanov/uah/internal/contextprep"
	"github.com/viktordanov/uah/internal/goal"
	"github.com/viktordanov/uah/internal/persistent"
)

// UserMessageMaxTokens caps the user messages a compaction keeps, as Codex
// does (COMPACT_USER_MESSAGE_MAX_TOKENS): the newest messages are kept whole
// until the cap, the one that crosses it is shortened in the middle, and
// older ones are left to the summary.
const UserMessageMaxTokens = 20_000

// heartbeatPrefix starts the user-role message the runner (v0.1.1,
// coordinator.postHeartbeat) adds while it waits for tool calls. It is not
// the user's, so a compaction leaves it to the summary, as Codex keeps only
// real user messages.
const heartbeatPrefix = "Heartbeat: waited "

// bytesPerToken is Codex's estimate (codex-rs/utils/string, APPROX_BYTES_PER_TOKEN).
const bytesPerToken = 4

// IsHeartbeat reports whether the item is the runner's heartbeat message.
func IsHeartbeat(item llm.Item) bool {
	m, ok := item.Data.(llm.Message)

	return ok && IsUserMessage(item) && strings.HasPrefix(m.Text, heartbeatPrefix)
}

// Kept is the user messages among covered that a compaction keeps, in
// order: heartbeats are left out, and the newest messages are kept up to
// maxTokens, Codex's build_compacted_history_with_limit. As Codex keeps
// them, the user's goal changes (/goal) stay whole whatever the cap, and
// the goal's continuation messages, uah's rather than the user's, are left
// to the summary.
func Kept(covered []llm.Item, maxTokens int) []llm.Item {
	var picked []llm.Item
	remaining := maxTokens
	for _, item := range slices.Backward(covered) {
		if !IsUserMessage(item) || IsHeartbeat(item) {
			continue
		}
		m, _ := item.Data.(llm.Message)
		switch kind, _ := goal.Parse(m.Text); {
		case kind == goal.KindUser:
			picked = append(picked, item)

			continue
		case kind != goal.KindNone, remaining <= 0:
			continue
		}
		tokens := ApproxTokens(m.Text)
		if tokens > remaining {
			// Shortened, the text is uah's, not the user's.
			m.Text, m.Origin = TruncateMiddle(m.Text, remaining), Origin
			item.Data = m
			remaining = 0
		} else {
			remaining -= tokens
		}
		picked = append(picked, item)
	}
	slices.Reverse(picked)

	return picked
}

// ProjectGoalSkills removes a repeated skill only after compaction has
// determined what the model can still see. Preserve the journal and the
// positions used to hash it. A summary can remove the prior copy, and a
// later version of the same skill can supersede an earlier identical one.
func ProjectGoalSkills(input []llm.Item) []llm.Item {
	var latest map[string]string
	var out []llm.Item
	var repeated []int
	start := 0
	for i, item := range input {
		m, ok := item.Data.(llm.Message)
		if ok && item.Type == llm.ItemMessage && m.Role == llm.RoleDeveloper {
			if name := mentionedSkill(m); name != "" {
				if latest == nil {
					latest = make(map[string]string)
				}
				if latest[name] == m.Text {
					repeated = append(repeated, i)
				}
				latest[name] = m.Text

				continue
			}
			if len(repeated) > 0 && contextprep.IsTaskUpdate(m.Text) {
				continue
			}
		}
		if len(repeated) == 0 || item.Type == llm.ItemConfigurationUpdate {
			continue
		}
		// The wrapper can only suppress an identical, still visible
		// developer body. It cannot authorize loading any skill.
		if IsUserMessage(item) {
			if kind, _ := goal.Parse(m.Text); kind == goal.KindContinuation {
				if out == nil {
					out = make([]llm.Item, 0, len(input)-len(repeated))
				}
				for _, index := range repeated {
					out = append(out, input[start:index]...)
					start = index + 1
				}
			}
		}
		repeated = repeated[:0]
	}
	if start == 0 {
		return input
	}

	return append(out, input[start:]...)
}

// Developer is the developer messages among covered that a compaction
// keeps whole: the harness's own context, as Codex keeps its initial
// context. That is the prepared context since the last clear, the latest
// corrections to it, and a fork's last note on its $TMPDIR (ForkNotePrefix),
// and persistent mode's messages as a fresh context renders them
// (persistent.Kept): its instructions while it is on, and the last
// budget with the last deadline. Every other developer message, such as a subagent's or a background
// shell's end, a skill a $mention loaded, a review's note, or the goal's
// steering, is left to the summary with the rest of the covered history:
// kept whole, they piled up over a long run until a compaction freed
// nothing and the session compacted after every command.
func Developer(covered []llm.Item) []llm.Item {
	return developerAfter(covered, 0)
}

// Persistent mode is independent of context preparation. Its settings
// survive a clear even when the previous prepared context does not.
func developerAfter(covered []llm.Item, floor int) []llm.Item {
	prepared, fork := -1, -1
	var updates contextprep.Recent
	var texts []string
	for i, item := range covered {
		m, ok := item.Data.(llm.Message)
		if !ok || item.Type != llm.ItemMessage || m.Role != llm.RoleDeveloper {
			continue
		}
		texts = append(texts, m.Text)
		if i < floor {
			continue
		}
		switch {
		case contextprep.IsPrepared(m.Text):
			prepared, fork, updates = i, -1, contextprep.Recent{}
			if m.Text == contextprep.Empty {
				prepared = -1
			}
		case strings.HasPrefix(m.Text, ForkNotePrefix):
			fork = i
		default:
			updates.Add(m.Text, i)
		}
	}
	var out []llm.Item
	indices := append(slices.Collect(maps.Values(updates.Indices())), prepared, fork)
	slices.Sort(indices)
	for _, i := range indices {
		if i >= 0 {
			out = append(out, covered[i])
		}
	}
	for _, text := range persistent.Kept(texts) {
		out = append(out, llm.Item{Type: llm.ItemMessage, Data: llm.Message{Role: llm.RoleDeveloper, Text: text}})
	}

	return out
}

// ForkNotePrefix begins the developer message a fork's first run gets on
// its own $TMPDIR (internal/engine/embedded, forkTempNote), which a
// compaction keeps.
const ForkNotePrefix = "You are a fork of the session above"

// Configured is the effort the last configuration update among covered
// set, "" when covered has none. A compaction drops the updates it covers,
// and the requests after it carry this effort instead, as Codex sets a new
// baseline after a compaction (uah's effort updates,
// internal/engine/embedded/adaptive.go).
func Configured(covered []llm.Item) llm.ReasoningEffort {
	for _, item := range slices.Backward(covered) {
		if u, ok := item.Data.(llm.ConfigurationUpdate); ok && item.Type == llm.ItemConfigurationUpdate {
			return u.ReasoningEffort
		}
	}

	return ""
}

// ApproxTokens is Codex's estimate of text's tokens: bytes/4, rounded up.
func ApproxTokens(text string) int {
	return (len(text) + bytesPerToken - 1) / bytesPerToken
}

// TruncateMiddle shortens text to about maxTokens, keeping its beginning and
// end on UTF-8 boundaries with Codex's marker between them ("…N tokens
// truncated…"), as codex-rs truncate_middle_with_token_budget does.
func TruncateMiddle(text string, maxTokens int) string {
	maxBytes := maxTokens * bytesPerToken
	if text == "" || (maxTokens > 0 && len(text) <= maxBytes) {
		return text
	}
	if maxBytes <= 0 {
		return fmt.Sprintf("…%d tokens truncated…", ApproxTokens(text))
	}
	marker := fmt.Sprintf("…%d tokens truncated…", ApproxTokens(text[maxBytes:]))
	left := maxBytes / 2
	right := maxBytes - left
	prefixEnd := 0
	for prefixEnd < len(text) {
		_, size := utf8.DecodeRuneInString(text[prefixEnd:])
		if prefixEnd+size > left {
			break
		}
		prefixEnd += size
	}
	suffixStart := len(text) - right
	for suffixStart < len(text) && !utf8.RuneStart(text[suffixStart]) {
		suffixStart++
	}
	suffixStart = max(suffixStart, prefixEnd)

	return text[:prefixEnd] + marker + text[suffixStart:]
}

// PinMaxTokens is the hybrid strategy's cap on pinned user messages
// (Pinned).
const PinMaxTokens = 30_000

// Pinned is the user messages among covered that the hybrid strategy pins,
// in order, the oldest protected (hypothesis H13): every message when they
// fit in maxTokens; else the oldest whole messages up to half of it, the
// first always, and the newest whole messages in the rest, the latest
// always, with a note where the middle was left out. A message is never
// cut, except the first or the latest when it alone is over its share.
// Heartbeats and the goal's continuation messages are left out, and the
// user's goal changes stay whole whatever the cap, as in Kept.
func Pinned(covered []llm.Item, maxTokens int) []llm.Item {
	msgs, total := pinCandidates(covered)
	if total <= maxTokens {
		out := make([]llm.Item, len(msgs))
		for i, m := range msgs {
			out[i] = m.item
		}

		return out
	}
	head, used := 0, 0 // msgs[:head] are kept
	for head < len(msgs) && (head == 0 || used+msgs[head].tokens <= maxTokens/2) {
		if head == 0 {
			msgs[0].shorten(maxTokens / 2)
		}
		used += msgs[head].tokens
		head++
	}
	tail := len(msgs) // msgs[tail:] are kept
	for tail > head && (tail == len(msgs) || used+msgs[tail-1].tokens <= maxTokens) {
		if tail == len(msgs) {
			msgs[tail-1].shorten(max(maxTokens-used, 1))
		}
		used += msgs[tail-1].tokens
		tail--
	}
	out := make([]llm.Item, 0, len(msgs))
	for _, m := range msgs[:head] {
		out = append(out, m.item)
	}
	left, leftTokens := 0, 0
	for _, m := range msgs[head:tail] {
		if m.always {
			out = append(out, m.item)
		} else {
			left, leftTokens = left+1, leftTokens+m.tokens
		}
	}
	if left > 0 {
		out = append(out, llm.Item{Type: llm.ItemMessage, Data: llm.Message{Role: llm.RoleUser, Text: fmt.Sprintf(
			"[uah left out %d of the user's messages here, about %s tokens, to fit; the summary log covers them.]", left, Commas(int64(leftTokens))), Origin: Origin}})
	}
	for _, m := range msgs[tail:] {
		out = append(out, m.item)
	}

	return out
}

// pinned is a user message Pinned can keep: its tokens, 0 for a goal
// change, which stays whatever the cap (always).
type pinned struct {
	item   llm.Item
	tokens int
	always bool
}

// shorten cuts the message in the middle to maxTokens when it is over.
// Shortened, the text is uah's, not the user's, so it carries Origin.
func (p *pinned) shorten(maxTokens int) {
	if p.tokens <= maxTokens {
		return
	}
	m, _ := p.item.Data.(llm.Message)
	m.Text, m.Origin = TruncateMiddle(m.Text, maxTokens), Origin
	p.item.Data, p.tokens = m, maxTokens
}

// pinCandidates are the user messages among covered that Pinned keeps
// whole when they fit, and their tokens in all.
func pinCandidates(covered []llm.Item) ([]pinned, int) {
	var out []pinned
	total := 0
	for _, item := range covered {
		if !IsUserMessage(item) || IsHeartbeat(item) {
			continue
		}
		m, _ := item.Data.(llm.Message)
		switch kind, _ := goal.Parse(m.Text); kind {
		case goal.KindUser:
			out = append(out, pinned{item: item, always: true})
		case goal.KindNone:
			t := ApproxTokens(m.Text)
			out, total = append(out, pinned{item: item, tokens: t}), total+t
		}
	}

	return out, total
}
