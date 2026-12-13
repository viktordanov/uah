package compaction

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/viktordanov/uah-core/harness/llm"

	"github.com/viktordanov/uah/internal/patch"
)

// The hybrid state block's budgets, in bytes per section, and the reloaded
// skills' in tokens: each skill's body and all of them, as S5's.
const (
	stateChangedBytes = 6000
	// stateFailingBytes and statePassedBytes share the attempts: the ones
	// whose last run failed first, then the ones that passed later.
	stateFailingBytes = 5000
	statePassedBytes  = 2000
	stateReadBytes    = 1200
	stateSkillsBytes  = 400
	stateAgentsBytes  = 400
	// stateCommandBytes bounds one attempt's command, and
	// stateOutcomeBytes its outcome.
	stateCommandBytes = 160
	stateOutcomeBytes = 240
	// ReloadSkillTokens and ReloadSkillsTokens bound the skill bodies the
	// hybrid strategy loads again: each, and all of them.
	ReloadSkillTokens  = 5_000
	ReloadSkillsTokens = 25_000
)

// Attempt is a command the history ran that failed at least once, its runs
// folded into one (hypothesis H11): a Bash command, or an apply_patch
// that did not apply ("apply_patch" and its files).
type Attempt struct {
	Command string
	// Runs and Failed count its runs, and Exit is its last failed run's
	// exit code (-1 for a patch).
	Runs, Failed, Exit int
	// Outcome is its last failed run's last line of stderr (else of its
	// output), or a patch's error.
	Outcome string
	// Passed is a run after its last failure that passed.
	Passed bool
}

// Attempts are the commands among items that failed at least once, in
// the order they last failed.
func Attempts(items []llm.Item) []Attempt {
	calls := map[string]llm.ToolCall{}
	byCommand := map[string]*Attempt{}
	var order []string
	note := func(cmd string, failed bool, exit int, outcome string) {
		a := byCommand[cmd]
		if a == nil {
			if !failed {
				return // only commands that failed are attempts
			}
			a = &Attempt{Command: cmd}
			byCommand[cmd] = a
		}
		a.Runs++
		if !failed {
			a.Passed = true

			return
		}
		a.Failed, a.Exit, a.Outcome, a.Passed = a.Failed+1, exit, outcome, false
		order = append(slices.DeleteFunc(order, func(c string) bool { return c == cmd }), cmd)
	}
	for _, item := range items {
		switch d := item.Data.(type) {
		case llm.ToolCall:
			calls[d.CallID] = d
		case llm.ToolResult:
			c, ok := calls[d.CallID]
			if !ok {
				continue
			}
			text := ResultText(d)
			switch c.Name {
			case toolBash:
				cmd := strings.TrimSpace(Argument(c.Arguments, "command"))
				if cmd == "" {
					continue
				}
				m := exitLine.FindAllStringSubmatch(text, -1)
				if len(m) == 0 {
					note(cmd, false, 0, "")

					continue
				}
				code, _ := strconv.Atoi(m[len(m)-1][1])
				note(cmd, true, code, lastLine(failureTail(text)))
			case patch.ToolName:
				cmd := "apply_patch " + strings.Join(patchTargets(c.Arguments), " ")
				note(cmd, !strings.HasPrefix(text, "Success."), -1, lastLine(text))
			}
		}
	}
	out := make([]Attempt, 0, len(order))
	for _, c := range order {
		out = append(out, *byCommand[c])
	}

	return out
}

// patchTargets are the files an apply_patch call's patch names.
func patchTargets(arguments string) []string {
	text, err := patch.ParseArgs(arguments)
	if err != nil {
		return nil
	}
	hunks, err := patch.Parse(text)
	if err != nil {
		return nil
	}
	var out []string
	for _, h := range hunks {
		if !slices.Contains(out, h.Target()) {
			out = append(out, h.Target())
		}
	}

	return out
}

// lastLine is text's last non-empty line, trimmed.
func lastLine(text string) string {
	lines := strings.Split(strings.TrimSpace(text), "\n")

	return strings.TrimSpace(lines[len(lines)-1])
}

func attemptEntries(attempts []Attempt) []string {
	out := make([]string, 0, len(attempts))
	for _, a := range attempts {
		entry := fmt.Sprintf("%#q", clip(oneLine(a.Command), stateCommandBytes))
		if a.Exit >= 0 {
			entry += fmt.Sprintf(" exit %d", a.Exit)
		} else {
			entry += " did not apply"
		}
		var notes []string
		if a.Runs > 1 {
			notes = append(notes, fmt.Sprintf("%d runs, %d failed", a.Runs, a.Failed))
		}
		if a.Passed {
			notes = append(notes, "passed later")
		}
		if len(notes) > 0 {
			entry += " (" + strings.Join(notes, ", ") + ")"
		}
		if a.Outcome != "" {
			entry += ": " + clipStart(a.Outcome, stateOutcomeBytes)
		}
		out = append(out, entry)
	}

	return out
}

// splitAttempts parts the attempts into the ones whose last run failed
// and the ones that passed later, each in order.
func splitAttempts(attempts []Attempt) (failing, passed []Attempt) {
	for _, a := range attempts {
		if a.Passed {
			passed = append(passed, a)
		} else {
			failing = append(failing, a)
		}
	}

	return failing, passed
}

// LoadedSkill is a skill SkillUse loaded: its name and the body it
// returned.
type LoadedSkill struct {
	Name, Body string
}

// LoadedSkills are the skills SkillUse loaded among items, each once with
// its latest body, newest first.
func LoadedSkills(items []llm.Item) []LoadedSkill {
	calls := map[string]llm.ToolCall{}
	var results []llm.ToolResult
	for _, item := range items {
		switch d := item.Data.(type) {
		case llm.ToolCall:
			calls[d.CallID] = d
		case llm.ToolResult:
			results = append(results, d)
		}
	}
	var out []LoadedSkill
	seen := map[string]bool{}
	for _, r := range slices.Backward(results) {
		c, ok := calls[r.CallID]
		name := Argument(c.Arguments, "name")
		if !ok || c.Name != toolSkillUse || name == "" || seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, LoadedSkill{Name: name, Body: ResultText(r)})
	}

	return out
}

// HybridState is what the hybrid strategy sends after its summary log,
// read by rules from the raw covered items, all of them each time so no
// fact erodes from one compaction to the next: the changed files (a git
// status from the history), the attempts that failed (Attempts), the
// files read, the skills and the open subagents, the focus, and the
// bodies of the skills used, loaded again, skillTokens in all and
// ReloadSkillTokens each at most. shellChanged, when set, gives the files
// a Bash command writes. "" when there is none of it.
func HybridState(covered []llm.Item, focus string, skillTokens int, shellChanged func(string) []string) string {
	f := HistoricalFacts(covered)
	var sections []string
	add := func(title string, entries []string, budget int) {
		if len(entries) > 0 {
			sections = append(sections, title+": "+fit(entries, budget))
		}
	}
	add("Changed files (like git status: apply_patch, and what shell commands wrote)", byDirectory(changedFiles(covered, f.Changed, shellChanged)), stateChangedBytes)
	failing, passed := splitAttempts(Attempts(covered))
	add("Attempts still failing (command, exit, runs: its last error), the latest last", attemptEntries(failing), stateFailingBytes)
	add("Attempts that failed, then passed", attemptEntries(passed), statePassedBytes)
	add("Files read", byDirectory(f.Read), stateReadBytes)
	add("Skills loaded", f.Skills, stateSkillsBytes)
	add("Open subagents", f.Agents, stateAgentsBytes)
	if focus = strings.TrimSpace(focus); focus != "" {
		sections = append(sections, "Compaction focus: "+clip(oneLine(focus), ledgerFocusBytes))
	}
	var b strings.Builder
	if len(sections) > 0 {
		b.WriteString("<uah_state>\nFacts uah read from the whole history before this point:\n" + strings.Join(sections, "\n") + "\n</uah_state>")
	}
	if skills := reloadSkills(LoadedSkills(covered), skillTokens); skills != "" {
		if b.Len() > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString(skills)
	}

	return b.String()
}

// changedFiles are the changed files' entries, in the order first changed:
// apply_patch's with their lines, then the ones shell commands wrote that
// apply_patch did not.
func changedFiles(covered []llm.Item, patched []FileChange, shellChanged func(string) []string) []string {
	out := changedEntries(patched)
	if shellChanged == nil {
		return out
	}
	seen := map[string]bool{}
	for _, c := range patched {
		seen[c.Path] = true
	}
	for _, item := range covered {
		c, ok := item.Data.(llm.ToolCall)
		if !ok || c.Name != toolBash {
			continue
		}
		for _, p := range shellChanged(Argument(c.Arguments, "command")) {
			if !seen[p] {
				seen[p] = true
				out = append(out, p+" (shell)")
			}
		}
	}

	return out
}

// reloadSkills are the skills' bodies, newest first, ReloadSkillTokens
// each (at most total) and total in all, as Claude Code loads them again
// after a compaction.
func reloadSkills(skills []LoadedSkill, total int) string {
	var b strings.Builder
	used := 0
	for _, s := range skills {
		body := clip(s.Body, min(ReloadSkillTokens, total)*bytesPerToken)
		if used += ApproxTokens(body); used > total {
			break
		}
		fmt.Fprintf(&b, "<skill name=%q>\n%s\n</skill>\n", s.Name, body)
	}
	if b.Len() == 0 {
		return ""
	}

	return "<reloaded_skills>\nThe skills used before this point, loaded again as they were last read:\n" + b.String() + "</reloaded_skills>"
}
