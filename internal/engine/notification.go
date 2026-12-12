package engine

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/viktordanov/uah/internal/compaction"
)

// Codex's <subagent_notification>: the user-role message that tells a
// parent's agent a subagent reached a final status (Codex
// core/src/context/subagent_notification.rs). internal/agents writes it and
// the TUI reads it, both through these two functions.
const (
	notificationOpen  = "<subagent_notification>"
	notificationClose = "</subagent_notification>"
)

// ChildOutcomes carries a child's newly verified operations to the
// manager before the run ends. Only the bounded handoff goes to a parent.
type ChildOutcomes struct {
	At       time.Time
	Outcomes []compaction.Outcome
}

func (e ChildOutcomes) OccurredAt() time.Time { return e.At }

// SubagentNotification is the message for the agent's final status, in
// Codex's status encoding ("interrupted", {"completed": "…"}, …).
func SubagentNotification(agentID string, status json.Marshaler, outcomes ...compaction.Outcome) (string, error) {
	body, err := json.Marshal(struct {
		AgentPath string               `json:"agent_path"`
		Status    json.Marshaler       `json:"status"`
		Outcomes  []compaction.Outcome `json:"tool_facts,omitempty"`
	}{agentID, status, outcomes})
	if err != nil {
		return "", err // a plain encoding
	}

	return notificationOpen + "\n" + string(body) + "\n" + notificationClose, nil
}

// NotificationFacts reads only the structured sibling of status. Text in
// a child's answer is never evidence of a tool result. The caller checks
// that the input was injected by the session.
func NotificationFacts(text string) map[string][]compaction.Outcome {
	body, found := strings.CutPrefix(text, notificationOpen)
	if !found {
		return nil
	}
	body, found = strings.CutSuffix(body, notificationClose)
	var n struct {
		AgentPath string               `json:"agent_path"`
		Outcomes  []compaction.Outcome `json:"tool_facts"`
	}
	if !found || json.Unmarshal([]byte(body), &n) != nil || n.AgentPath == "" || len(n.Outcomes) == 0 {
		return nil
	}

	return map[string][]compaction.Outcome{n.AgentPath: n.Outcomes}
}

// ParseSubagentNotification reads such a message: the agent's ID and its
// state's name (completed, errored, interrupted, …). ok is false for any
// other text.
func ParseSubagentNotification(text string) (agentID, state string, ok bool) {
	body, found := strings.CutPrefix(strings.TrimSpace(text), notificationOpen)
	if !found {
		return "", "", false
	}
	body, _ = strings.CutSuffix(body, notificationClose)
	var n struct {
		AgentPath string          `json:"agent_path"`
		Status    json.RawMessage `json:"status"`
	}
	if json.Unmarshal([]byte(strings.TrimSpace(body)), &n) != nil {
		return "", "", false
	}
	if json.Unmarshal(n.Status, &state) == nil {
		return n.AgentPath, state, true
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal(n.Status, &obj) == nil {
		for k := range obj {
			return n.AgentPath, k, true
		}
	}

	return n.AgentPath, "", true
}
