package state

import (
	"strings"
	"unicode"

	"github.com/viktordanov/uah-core/harness/tool"

	"github.com/viktordanov/uah/internal/agents"
	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/goal"
	"github.com/viktordanov/uah/internal/patch"
)

// The agent's tools as the transcript names them, in one place: the label
// in the call column and what a group of calls counts each call as. Every
// tool call joins the group between two updates unless a rule below keeps
// it out, so a tool this table does not know still groups, as a "tool
// call", and reads as its name's first word in capitals.

// toolKind is one tool's names in the transcript.
type toolKind struct {
	label string // the call column's label ("" reads the name)
	noun  string // what a group counts a call as, singular ("" never groups)
}

// Labels more than one tool shows, and the name uah gave wait_agent
// before, which past sessions' calls still carry.
const (
	labelWait      = "WAIT"
	labelGoal      = "GOAL"
	toolWaitBefore = "wait"
)

// Group nouns: the advisor's and the agent tools' a switch in /config can keep out.
const (
	nounAdvisor = "advisor call"
	nounAgent   = "agent action"
	nounTool    = "tool call" // a tool the table does not know
	nounGoal    = "goal call"
)

var toolKinds = map[string]toolKind{
	BashToolName:           {"RAN", "command"},
	toolSkill:              {"SKILL", "skill"},
	patch.ToolName:         {"EDIT", "edit"},
	engine.AdvisorToolName: {"ADVISE", nounAdvisor},
	ComputerUseToolName:    {"USE", "Computer Use call"},
	WebSearchTool:          {"WEB", "web search"},
	tool.ViewImageName:     {"VIEW", "image view"},
	toolWaitShell:          {labelWait, "shell action"},
	toolKillShell:          {"KILL", "shell action"},
	goal.GetToolName:       {labelGoal, nounGoal},
	goal.CreateToolName:    {labelGoal, nounGoal},
	goal.UpdateToolName:    {labelGoal, nounGoal},
	agents.ToolSpawn:       {"SPAWN", nounAgent},
	agents.ToolSend:        {"SEND", nounAgent},
	agents.ToolWait:        {labelWait, nounAgent},
	toolWaitBefore:         {labelWait, nounAgent},
	agents.ToolClose:       {"CLOSE", nounAgent},
	agents.ToolResume:      {"RESUME", nounAgent},
	// A question waits for the user, so it keeps its own row.
	engine.QuestionToolName: {"ASK", ""},
}

// ToolLabel is a tool's call-column label: the table's, MCP for a server's
// tools, else the first word of the name in capitals ("SkillUse" is SKILL,
// "view_image" is VIEW).
func ToolLabel(name string) string {
	if k, ok := toolKinds[name]; ok && k.label != "" {
		return k.label
	}
	if isMCP(name) {
		return "MCP"
	}
	name, _, _ = strings.Cut(name, "_")
	for i, r := range name {
		if i > 0 && unicode.IsUpper(r) {
			name = name[:i]

			break
		}
	}

	return strings.ToUpper(name)
}

// toolNoun is what a group counts a call of the tool as; "" keeps it on its
// own row.
func toolNoun(name string) string {
	if k, ok := toolKinds[name]; ok {
		return k.noun
	}
	if isMCP(name) {
		return "MCP call"
	}

	return nounTool
}

// agentTool reports whether a tool starts, messages, waits for or ends
// subagents.
func agentTool(name string) bool { return toolKinds[name].noun == nounAgent }
