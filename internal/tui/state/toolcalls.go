package state

import (
	"cmp"
	"strings"

	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/bashargs"
	"github.com/viktordanov/uah/internal/cmdparse"
	"github.com/viktordanov/uah/internal/engine"
)

// Tool calls read as what they do (the gallery's R6; docs/design/tool-calls.md):
// a command as READ, LIST, or SEARCH and its targets, or as the command
// without its wrappers; an MCP call as its server, tool, and arguments;
// skills loaded one after another on one line. The shape is made once,
// when the call arrives, so drawing does no parsing.

// Tool names in recorded calls, independent of which tools are enabled.
const (
	BashToolName        = "Bash"
	ComputerUseToolName = "computer_use"
	toolSkill           = "SkillUse"
)

// NoMatches distinguishes a search with no hits from a failed command.
func (it *Item) NoMatches() bool {
	return it.Verb == cmdparse.LabelSearch && it.Tool == ToolFailed && it.Detail == "exit 1" && it.ErrorLine == ""
}

// NotRun reports a call the engine refused to run, which says so in its
// result: a denial's row counts it, if anything does, not its failure.
// Only a bridge call and Computer Use say it in the error line, which
// for a command is its own output.
func (it *Item) NotRun() bool {
	if it.Tool != ToolFailed {
		return false
	}
	if refusal(it.Detail) {
		return true
	}

	return (strings.HasPrefix(it.Key, "bridge:") || it.Name == ComputerUseToolName) && refusal(it.ErrorLine)
}

// refusal reports the engine's words for a call it did not run: a denied
// command, edit or MCP call, a declined Computer Use request, and a
// declined desktop script (script_access.go).
func refusal(text string) bool {
	for _, prefix := range []string{"not run:", "computer use not approved", "desktop app access not approved", "computer use from this command not approved"} {
		if strings.HasPrefix(text, prefix) {
			return true
		}
	}

	return false
}

// marks are what an item counts in its group's header: a failed call,
// a call the auto-reviewer approved (its Note), and a decision row.
type marks struct{ failed, denied, approved int }

func (it *Item) marks() marks {
	var m marks
	switch it.Kind {
	case KindTool:
		if it.Tool == ToolFailed && !it.NoMatches() && !it.NotRun() {
			m.failed = 1
		}
		if it.Note != "" {
			m.approved = 1
		}
	case KindNotice:
		switch it.decision {
		case decisionDenied:
			m.denied = 1
		case decisionApproved:
			m.approved = 1
		}
	}

	return m
}

// onToolCalled adds a tool call's line.
func (s *State) onToolCalled(e core.ToolCalled) {
	it := s.toolCall(e)
	if e.Name == toolSkill {
		s.joinSkill(&it)
	}
	s.put(it)
}

// toolCall is a tool call's line, shaped: a command's summary, an MCP
// call's parts, the agent's questions.
func (s *State) toolCall(e core.ToolCalled) Item {
	it := Item{Kind: KindTool, Key: "call:" + e.CallID, Name: e.Name, Label: s.eventLabel(e), Tool: ToolCalled, Started: e.At}
	switch {
	case e.Name == BashToolName:
		it.Command = bashCommand(e.Arguments, e.Label)
		sum := cmdparse.Summarize(it.Command, s.pathEnv())
		it.Verb, it.Parts = sum.Label, sum.Parts
		if bashargs.Background(e.Arguments) {
			it.Verb = verbBackground // its shell's ID joins the line once it runs (onShellUpdated)
		}
	case e.Name == toolWaitShell || e.Name == toolKillShell:
		it.Verb, it.Parts = shellCallParts(e.Name, e.Arguments)
	case isMCP(e.Name):
		it.Parts = mcpParts(e.Name, e.Arguments)
	case e.Name == engine.QuestionToolName:
		it.Verb, it.Parts = "ASK", []cmdparse.Part{{Text: questionParts(e.Arguments)}}
	case e.Name == engine.AdvisorToolName:
		it.Parts = []cmdparse.Part{{Text: engine.AdvisorToolName}}
	}

	return it
}

// pathEnv is where the session's commands run, for their paths.
func (s *State) pathEnv() cmdparse.Env {
	return cmdparse.Env{Workspace: cmp.Or(s.Settings.Workspace, s.loadedWorkspace), Home: s.Home}
}

// bashCommand is a Bash call's command from its arguments, else the
// runner's label (cut to 120 characters).
func bashCommand(arguments, label string) string {
	return cmp.Or(bashargs.Command(arguments), label)
}

// joinSkill puts a skill loaded right after another on that one's line.
func (s *State) joinSkill(it *Item) {
	if len(s.Items) == 0 {
		return
	}
	prev := s.Items[len(s.Items)-1]
	if prev.MergedInto != "" {
		i, ok := s.index.at(prev.MergedInto)
		if !ok {
			return
		}
		prev = s.Items[i]
	}
	if prev.Kind != KindTool || prev.Name != toolSkill || prev.Tool == ToolFailed || prev.Tool == ToolStopped {
		return
	}
	it.MergedInto = prev.Key
	s.update(prev.Key, func(head *Item) {
		if len(head.Group) == 0 {
			head.Group = []string{head.Label}
		}
		head.Group = append(head.Group, it.Label)
	})
}

// unmerge gives a joined call that failed its own line again, so the
// failure shows.
func (s *State) unmerge(key string) {
	i, ok := s.index.at(key)
	if !ok || s.Items[i].MergedInto == "" {
		return
	}
	head, label := s.Items[i].MergedInto, s.Items[i].Label
	s.update(key, func(it *Item) { it.MergedInto = "" })
	s.update(head, func(it *Item) {
		for j, name := range it.Group {
			if name == label && j > 0 {
				it.Group = append(it.Group[:j:j], it.Group[j+1:]...)

				break
			}
		}
	})
}

// onToolOutput puts a finished call's output on its line: the line that
// says why a command failed, an MCP call's result or error, or the
// advisor's advice, whole, which the detailed view shows (failed, why it
// got none, with the command's stderr).
func (s *State) onToolOutput(e engine.ToolOutput) {
	s.update("call:"+e.CallID, func(it *Item) {
		switch {
		case it.Name == engine.AdvisorToolName:
			it.Result = displayText(e.Result)
			if e.Error != "" {
				it.ErrorLine = errorLine(e)
			}
		case e.Error != "" || e.Output != "":
			it.ErrorLine = errorLine(e)
		case isMCP(it.Name):
			it.Result = resultSummary(e.Result, e.Size)
		}
	})
}

// errorLine is why a call failed: the last line of its error, else of its
// output, without control characters, which could act on the terminal.
func errorLine(e engine.ToolOutput) string {
	if e.Error != "" {
		return displayText(lastLine(e.Error))
	}

	return displayText(lastLine(e.Output))
}

// attachApproval puts the auto-reviewer's approval under the call it
// approved, the latest one with that command, and reports whether it
// found it.
func (s *State) attachApproval(command, note string) bool {
	want := oneLine(command)
	name, _, _ := strings.Cut(want, " ")
	for i := len(s.Items) - 1; i >= 0 && i >= len(s.Items)-maxApprovalLookback; i-- {
		it := s.Items[i]
		if it.Kind != KindTool || it.Note != "" {
			continue
		}
		if (it.Command != "" && oneLine(it.Command) == want) || (strings.HasPrefix(name, "mcp__") && it.Name == name) {
			s.update(it.Key, func(it *Item) { it.Note = note })

			return true
		}
	}

	return false
}

// maxApprovalLookback is how many items back an approval looks for its
// call: the calls of one response, and what came between.
const maxApprovalLookback = 64
