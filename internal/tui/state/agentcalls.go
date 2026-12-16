package state

import (
	"cmp"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/session"
)

// The agent tools' calls read as names, not JSON: "WAIT  Ada, Rex",
// "SPAWN  Ada · gpt-6-luna low · Summarize…".

// agentTargets are the agent tools that name existing subagents.
var agentTargets = map[string]bool{
	"wait_agent": true, "wait": true, "close_agent": true, "send_input": true, "resume_agent": true,
}

// agentTool reports whether a tool starts, messages, waits for or ends
// subagents; its calls group as agent actions.
func agentTool(name string) bool { return name == "spawn_agent" || agentTargets[name] }

// callLabel is what a tool call's line shows: the agent tools name their
// subagents by nickname, and arguments of one string field show as that
// string (`{"name":"i-have-adhd"}` is i-have-adhd). It reads the full
// arguments, since the label is cut at 120 characters, which leaves a
// long message's JSON unreadable; without them, the label. It is shaped
// once, when the call arrives, so drawing does no parsing.
func (s *State) callLabel(name, label, arguments string) string {
	whole := cmp.Or(arguments, label)
	if agentTargets[name] {
		if text, ok := s.agentCallLabel(whole); ok {
			return text
		}

		return label
	}
	var args map[string]any
	if json.Unmarshal([]byte(whole), &args) == nil && len(args) == 1 {
		for _, v := range args {
			if str, ok := v.(string); ok {
				return str
			}
		}
	}

	return label
}

// agentCallLabel is the label of an agent tool call that names subagents:
// their nicknames, then the message a send_input carries; false when the
// arguments are not JSON.
func (s *State) agentCallLabel(arguments string) (string, bool) {
	var args struct {
		Targets []string `json:"targets"`
		Target  string   `json:"target"`
		ID      string   `json:"id"`
		Message string   `json:"message"`
	}
	if json.Unmarshal([]byte(arguments), &args) != nil {
		return "", false
	}
	var names []string
	for _, id := range append(args.Targets, args.Target, args.ID) {
		if id != "" {
			names = append(names, s.agentName(id))
		}
	}

	return joinDetail(strings.Join(names, ", "), oneLine(args.Message)), true
}

// agentName is a subagent's nickname, else its short ID.
func (s *State) agentName(id string) string {
	if i, ok := s.index.at("agent:" + id); ok && s.Items[i].Name != "" {
		return s.Items[i].Name
	}

	return session.ShortID(id)
}

// labelSpawn names the spawn_agent call that started a subagent once the
// subagent reports: its nickname, model and effort, and task.
func (s *State) labelSpawn(e engine.AgentUpdated) {
	if e.CallID == "" {
		return
	}
	forked := ""
	if e.Forked {
		forked = "forked"
	}
	s.update("call:"+e.CallID, func(it *Item) {
		it.Label = joinDetail(e.Nickname, strings.TrimSpace(e.Model+" "+e.Effort), forked, e.Task)
	})
}

// settle keeps how a subagent ended when it is closed afterwards: a
// completed or failed child that close_agent shuts down still reads done
// or failed.
func settle(prev, next string) string {
	if next == engine.AgentShutdown && (prev == engine.AgentCompleted || prev == engine.AgentErrored) {
		return prev
	}

	return next
}

// agentNote reads Codex's <subagent_notification>, which a subagent's end
// sends the main agent as a message, as a line of the transcript:
// "Ada completed; the main agent was told".
func (s *State) agentNote(text string) (string, bool) {
	id, state, ok := engine.ParseSubagentNotification(text)
	if !ok {
		return "", false
	}

	return fmt.Sprintf("%s %s; the main agent was told", s.agentName(id), state), true
}
