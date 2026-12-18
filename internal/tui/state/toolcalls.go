package state

import (
	"cmp"
	"slices"
	"strings"

	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/bashargs"
	"github.com/viktordanov/uah/internal/cmdparse"
	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/patch"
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

// marks are what an item adds to its group's header besides its count:
// a failure, a call declined by the auto-reviewer or the user, and an
// approval note.
type marks struct{ failed, denied, approved int }

func (it *Item) marks() marks {
	var m marks
	if it.Kind != KindTool {
		return m
	}
	switch {
	case it.Denied:
		m.denied = 1
	case it.Tool == ToolFailed && !it.NoMatches():
		m.failed = 1
	}
	if it.Note != "" && !it.Denied {
		m.approved = 1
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
	if e.Name == patch.ToolName {
		it.args = patchTargets(e.Arguments, s.Settings.Workspace)
	}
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
		it.Parts, it.args = mcpParts(e.Name, e.Arguments), cmp.Or(strings.TrimSpace(e.Arguments), "{}") // as its prompt names them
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
		if it.Verb == verbBackground {
			it.shell = cmp.Or(launchedShell(e.Output), launchedShell(e.Result), it.shell)
		}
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

// attachApproval puts the auto-reviewer's or the user's decision under
// the call it decided, and reports whether it found it. A denial also
// marks the call Denied.
//
// The call whose command, or MCP arguments, or edited paths, are the
// prompt's exactly is it; then one that differs only in spacing; then,
// for an MCP call or an edit that does not say, one of the same tool. A
// decision comes before its call runs, so of parallel matches the earliest
// that has not finished gets it; else the latest does.
func (s *State) attachApproval(command, note string, denied bool) bool {
	var best [4][2]string // by how well it matches: the earliest pending call, the latest call
	for i := len(s.Items) - 1; i >= 0 && i >= len(s.Items)-maxApprovalLookback; i-- {
		it := &s.Items[i]
		if it.Kind != KindTool || it.Note != "" {
			continue
		}
		score := decides(it, command)
		if score == 0 {
			continue
		}
		if best[score][1] == "" {
			best[score][1] = it.Key
		}
		if it.Tool == ToolCalled || it.Tool == ToolRunning {
			best[score][0] = it.Key
		}
	}
	for score := len(best) - 1; score > 0; score-- {
		if key := cmp.Or(best[score][0], best[score][1]); key != "" {
			s.update(key, func(it *Item) { it.Note, it.Denied = note, denied })

			return true
		}
	}

	return false
}

// decides is how well a prompt's command names a call: 3 exactly, 2 but
// for spacing, 1 by its tool alone, 0 not at all.
func decides(it *Item, command string) int {
	if it.Command != "" {
		switch {
		case it.Command == command:
			return 3
		case oneLine(it.Command) == oneLine(command):
			return 2
		}

		return 0
	}
	name, rest, _ := strings.Cut(strings.TrimSpace(command), " ")
	switch {
	case it.Name != name || !(isMCP(name) || name == patch.ToolName):
		return 0
	case it.args == "" || rest == "":
		return 1
	case name == patch.ToolName:
		if covers(it.args, rest) {
			return 3
		}
	case it.args == rest:
		return 3
	case oneLine(it.args) == oneLine(rest):
		return 2
	}

	return 0 // the prompt names another call's arguments
}

// patchTargets are the paths an edit's arguments change, absolute, one
// per line; "" when they do not parse.
func patchTargets(arguments, cwd string) string {
	text, err := patch.ParseArgs(arguments)
	if err != nil {
		return ""
	}
	hunks, err := patch.Parse(text)
	if err != nil {
		return ""
	}

	return strings.Join(patch.Paths(cwd, hunks), "\n")
}

// covers reports whether every path a patch prompt names ("apply_patch
// /a 'b c'") is one the edit changes.
func covers(targets, prompt string) bool {
	paths := strings.Split(targets, "\n")
	for _, p := range promptPaths(prompt) {
		if !slices.Contains(paths, p) {
			return false
		}
	}

	return true
}

// promptPaths splits a patch prompt's paths, each bare or single-quoted
// as the engine writes them (patchCommand).
func promptPaths(s string) []string {
	var out []string
	for s = strings.TrimSpace(s); s != ""; s = strings.TrimSpace(s) {
		if s[0] != '\'' {
			word, after, _ := strings.Cut(s, " ")
			out, s = append(out, word), after

			continue
		}
		var b strings.Builder
		for s = s[1:]; ; {
			i := strings.IndexByte(s, '\'')
			if i < 0 {
				b.WriteString(s)
				s = ""

				break
			}
			b.WriteString(s[:i])
			s = s[i+1:]
			if !strings.HasPrefix(s, `\''`) {
				break
			}
			b.WriteByte('\'')
			s = s[3:]
		}
		out = append(out, b.String())
	}

	return out
}

// maxApprovalLookback is how many items back an approval looks for its
// call: the calls of one response, and what came between.
const maxApprovalLookback = 64
