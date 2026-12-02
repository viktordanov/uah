package evalrun

import (
	"context"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/viktordanov/uah-core/harness/llm"

	"github.com/viktordanov/uah/internal/compaction"
)

// ClaudeCodeStyle is S5: a compaction shaped as Claude Code's is, after
// docs/ledger/164-compaction-quality/research.md (the Claude Code row and
// strategy 3). At each compaction it covers everything but the pending
// turn, with no elision, and the request after it has:
//
//   - every earlier user message, word for word, with a note that standing
//     instructions still apply and one-time approvals do not;
//   - a summary in nine sections, which the model writes after an
//     <analysis> scratchpad that is dropped;
//   - what Claude Code loads again, as far as the history shows it: the
//     bodies of the skills used, and the last output that read each of up
//     to five recently touched files.
const ClaudeCodeStyle = "claude code style"

// claudeCodePrompt is S5's summary prompt, in uah's words, from the
// sections the research names.
const claudeCodePrompt = `Your task is to write a detailed summary of the conversation so far, so that work can go on without it. The summary replaces the conversation: what it leaves out is lost.

First think it through inside <analysis> tags: go through the conversation in order, and for each part note what the user asked, what you did, the files and code involved, the errors and how they were fixed, and the user's feedback. This analysis is thrown away.

Then write the summary inside <summary> tags, with these nine sections:

1. Primary request and intent: everything the user asked for, in detail.
2. Key technical concepts: the technologies, frameworks and ideas that matter.
3. Files and code sections: each file read, changed or made, why it matters, and the important code, with short snippets.
4. Errors and fixes: each error met, how it was fixed, and what the user said about it.
5. Problem solving: the problems solved, and the troubleshooting still going on.
6. All user messages: every message the user wrote that is not a tool result, briefly, in order.
7. Pending tasks: the tasks the user asked for that are not done yet.
8. Current work: exactly what was being worked on just before this summary, with file names and snippets.
9. Optional next step: the next step, only when it follows directly from the user's latest request and the current work; quote the latest request word for word.`

// standingNote follows S5's summary.
const standingNote = "The user's earlier messages are kept above, word for word. Instructions in them that are meant to last still apply; an approval given for one action does not carry over to new actions."

// The reload budgets, in tokens: a skill's body, all skills' bodies, and a
// file's last read output; and how many recent files are loaded again.
const (
	reloadSkillTokens = 5_000
	reloadSkillsTotal = 25_000
	reloadFileTokens  = 5_000
	reloadFiles       = 5
	// keepAllMessages keeps every earlier user message (Record.Keep).
	keepAllMessages = 1 << 30
)

// claudeCodeChained is S5 as a Chained strategy; its summaries use
// claudeCodePrompt.
func claudeCodeChained() Chained {
	return Chained{Name: ClaudeCodeStyle, Compactor: CompactorFunc(chainClaudeCode), Prompt: claudeCodePrompt}
}

func chainClaudeCode(ctx context.Context, history []llm.Item, prev *compaction.Record, env Env) (compaction.Record, int64, error) {
	n := compaction.Coverable(history)
	if n == 0 {
		return compaction.Record{}, 0, errNothingToCover
	}
	text, call, err := chainSummaryText(ctx, history[:1+n], prev, env)
	if err != nil {
		return compaction.Record{}, 0, err
	}
	rec, err := compaction.NewRecordCovering(history, n, SummaryOf(text)+"\n\n"+standingNote, compaction.TriggerAuto, "", time.Time{})
	if err != nil {
		return compaction.Record{}, 0, err
	}
	rec.Keep = keepAllMessages
	if prev != nil {
		rec.Floor = min(prev.Floor, n)
	}
	rec.Ledger = Reload(history[1+rec.Floor : 1+n])

	return rec, call, nil
}

// SummaryOf is the summary the model wrote: inside <summary> tags, else
// the text without its <analysis> scratchpad.
func SummaryOf(text string) string {
	if _, rest, ok := strings.Cut(text, "<summary>"); ok {
		body, _, _ := strings.Cut(rest, "</summary>")

		return strings.TrimSpace(body)
	}
	if before, rest, ok := strings.Cut(text, "<analysis>"); ok {
		_, after, _ := strings.Cut(rest, "</analysis>")

		return strings.TrimSpace(before + after)
	}

	return strings.TrimSpace(text)
}

// Reload is what S5 loads again after a compaction, from the covered
// items, since the past workspace is gone: the body of each skill used,
// newest first (reloadSkillTokens each, reloadSkillsTotal in all), and for
// each of the reloadFiles files touched last, the last output that read it
// (reloadFileTokens at most, else its path only). "" when there is none.
func Reload(items []llm.Item) string {
	calls := map[string]llm.ToolCall{}
	var results []llm.ToolResult // in order
	for _, item := range items {
		switch d := item.Data.(type) {
		case llm.ToolCall:
			calls[d.CallID] = d
		case llm.ToolResult:
			results = append(results, d)
		}
	}
	var b strings.Builder
	skills, used := map[string]bool{}, 0
	for _, r := range slices.Backward(results) {
		c, ok := calls[r.CallID]
		name := compaction.Argument(c.Arguments, "name")
		if !ok || c.Name != "SkillUse" || name == "" || skills[name] {
			continue
		}
		skills[name] = true
		body := clipTokens(compaction.ResultText(r), reloadSkillTokens)
		if used += compaction.ApproxTokens(body); used > reloadSkillsTotal {
			break
		}
		fmt.Fprintf(&b, "<skill name=%q>\n%s\n</skill>\n", name, body)
	}
	for _, p := range recentFiles(items, reloadFiles) {
		out, ok := lastRead(results, calls, p)
		if ok && compaction.ApproxTokens(out) <= reloadFileTokens {
			fmt.Fprintf(&b, "<file path=%q>\n%s\n</file>\n", p, out)
		} else {
			fmt.Fprintf(&b, "<file path=%q/>\n", p)
		}
	}
	if b.Len() == 0 {
		return ""
	}

	return "<reloaded_after_compaction>\nLoaded again after the compaction, as they were last read in this session:\n" + b.String() + "</reloaded_after_compaction>"
}

// recentFiles are the last n distinct files the calls touched, newest
// first: changed by apply_patch or a Bash command, or named by one.
func recentFiles(items []llm.Item, n int) []string {
	var out []string
	for _, item := range slices.Backward(items) {
		c, ok := item.Data.(llm.ToolCall)
		if !ok {
			continue
		}
		var paths []string
		switch c.Name {
		case "apply_patch":
			for _, f := range compaction.ExtractFacts([]llm.Item{item}).Changed {
				paths = append(paths, f.Path)
			}
		case toolBash:
			cmd := compaction.Argument(c.Arguments, "command")
			paths = append(ShellChanged(cmd), compaction.PathsIn(cmd)...)
		}
		for _, p := range paths {
			if !slices.Contains(out, p) {
				out = append(out, p)
			}
			if len(out) == n {
				return out
			}
		}
	}

	return out
}

// readers are the programs whose output is a file's content.
var readers = []string{"cat", "sed", "head", "tail", "nl", "bat", "less"}

// lastRead is the output of the last Bash command that read the file p.
func lastRead(results []llm.ToolResult, calls map[string]llm.ToolCall, p string) (string, bool) {
	for _, r := range slices.Backward(results) {
		c, ok := calls[r.CallID]
		if !ok || c.Name != toolBash {
			continue
		}
		for _, cmd := range simpleCommands(shellWords(compaction.Argument(c.Arguments, "command"))) {
			if len(cmd) > 1 && slices.Contains(readers, path.Base(cmd[0])) && slices.ContainsFunc(cmd[1:], func(a string) bool { return a == p || samePath(a, p) }) {
				return compaction.ResultText(r), true
			}
		}
	}

	return "", false
}

// clipTokens keeps the start of s within about tokens tokens.
func clipTokens(s string, tokens int) string {
	return clip(s, tokens*4)
}

// toolBash is the Bash tool's name.
const toolBash = "Bash"
