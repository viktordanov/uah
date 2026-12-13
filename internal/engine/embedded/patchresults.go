package embedded

import (
	"github.com/viktordanov/uah-core/harness/llm"

	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/patch"
)

// The translator strips the version frames before returning a tool
// result. Bind their lengths to exactly that rendered text and call.
type patchResult struct {
	at     marker
	notice compaction.PatchNotice
}

func (h *toolHistory) recordNotice(at marker, reason string) {
	text, rules := decodeNotice(reason)
	if len(rules) == 0 {
		return
	}
	n := compaction.PatchNotice{Source: patchSource(at.id, reason)}
	for _, rule := range rules {
		n.Sizes = append(n.Sizes, len(rule.text))
	}
	n.Hash = n.Digest(text)
	h.notices = append(h.notices, patchResult{at: at, notice: n})
}

// Only a matching tool at the requesting turn can supply instructions.
// A pasted notice, a different tool or an overlapping call cannot.
func (h *toolHistory) patchResults(input []llm.Item, b toolBoundary) []compaction.PatchNotice {
	if h == nil || b.notices == 0 {
		return nil
	}
	pos := positions(input)
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []compaction.PatchNotice
	for _, v := range h.notices[:b.notices] {
		p := pos[v.at]
		if h.overlap[v.at] || p.call == 0 || p.result <= p.call {
			continue
		}
		call, ok := input[p.call].Data.(llm.ToolCall)
		if !ok || call.Name != patch.ToolName {
			continue
		}
		n := v.notice
		n.Call, n.Result = p.call, p.result
		out = append(out, n)
	}

	return out
}

func patchSource(callID, reason string) string {
	return fingerprint(callID + "\x00" + reason)
}

// Only the result of a successful compaction can stand in for the
// developer input on the next turn. Bind the full, unrendered version
// too: two truncated rules can have identical displayed text.
func (s *preparedState) confirmNotices(rec compaction.Record) {
	if s == nil || len(rec.Notices) == 0 {
		return
	}
	sources := make(map[string]bool, len(rec.Notices))
	for _, n := range rec.Notices {
		sources[n.Source] = true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for topic, rule := range s.directoryRules {
		if s.known[topic] == refreshRequired && rule.source != "" && sources[rule.source] {
			s.known[topic] = rule.version
		}
	}
}
