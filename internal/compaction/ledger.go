package compaction

import (
	"fmt"
	"math"
	"path"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/viktordanov/uah-core/harness/llm"
)

// LedgerMaxTokens caps the state ledger by default (Settings.LedgerTokens
// sets another cap). Each list keeps its newest entries and says how many
// it left out. It was 850 until item 164 measured that cap dropping the
// older failures of long sessions: at 4,000 the six measured sessions kept
// every failing command through six compactions, for about 1k more tokens
// (docs/design/compaction-quality, s1c-report.md and e6.md); 8,000
// leaves room for longer sessions, and a ledger takes only what it needs.
const LedgerMaxTokens = 8000

// ledgerShareTokens is the cap the section shares below are sized for;
// another cap scales each share.
const ledgerShareTokens = 850

// The ledger's share of ledgerShareTokens, in bytes, per section.
const (
	ledgerChangedBytes = 1000
	ledgerFailingBytes = 1100
	ledgerReadBytes    = 700
	ledgerSkillsBytes  = 250
	ledgerAgentsBytes  = 250
	ledgerFocusBytes   = 100
	// ledgerTailBytes bounds one failing command's stderr tail.
	ledgerTailBytes = 240
)

// Ledger is the state ledger uah appends to a summary: the facts of the
// covered items (ExtractFacts) in a fixed, compact format, so what the
// next turns rely on survives however the model wrote the summary. It is
// empty when the items established none of it. It is LedgerWithin at
// LedgerMaxTokens.
func Ledger(covered []llm.Item, focus string) string {
	return LedgerWithin(covered, focus, LedgerMaxTokens)
}

// LedgerWithin is the state ledger capped at about maxTokens: each
// section's share of ledgerShareTokens scaled to it (LedgerMaxTokens when
// maxTokens is not positive).
func LedgerWithin(covered []llm.Item, focus string, maxTokens int, outcomes ...Outcome) string {
	return liveLedger(ExtractFacts(covered, outcomes...), focus, maxTokens)
}

func liveLedger(f Facts, focus string, maxTokens int) string {
	if maxTokens <= 0 {
		maxTokens = LedgerMaxTokens
	}
	// Leave room for headings, omission counts and the frame without
	// consuming a small budget before any entries are considered.
	reserve := min(128, maxTokens/4)

	return ledgerFor(f, focus, maxTokens-reserve, "Failing commands (unresolved jobs)")
}

// HistoricalLedger keeps the original untyped scoring fixture available
// to the compaction lab. It never supplies facts to a model run.
func HistoricalLedger(covered []llm.Item, focus string, maxTokens int) string {
	return ledgerFor(HistoricalFacts(covered), focus, maxTokens, "Failing commands (their last run failed)")
}

func ledgerFor(f Facts, focus string, maxTokens int, failureTitle string) string {
	if maxTokens <= 0 {
		maxTokens = LedgerMaxTokens
	}
	var sections []string
	add := func(title string, entries []string, budget int) {
		if len(entries) > 0 {
			sections = append(sections, title+": "+fit(entries, sectionBytes(budget, maxTokens)))
		}
	}
	add("Changed files (apply_patch)", byDirectory(changedEntries(f.Changed)), ledgerChangedBytes)
	add(failureTitle, failingEntries(f.Failing), ledgerFailingBytes)
	paths := ledgerReadBytes
	if len(f.Read) > 0 && len(f.Mentioned) > 0 {
		paths /= 2
	}
	add("Files read", byDirectory(f.Read), paths)
	add("Files mentioned", byDirectory(f.Mentioned), paths)
	add("Skills loaded (SkillUse again for the body)", f.Skills, ledgerSkillsBytes)
	add("Open subagents", f.Agents, ledgerAgentsBytes)
	if focus = strings.TrimSpace(focus); focus != "" {
		sections = append(sections, "Compaction focus: "+clip(oneLine(focus), ledgerFocusBytes))
	}
	if len(sections) == 0 {
		return ""
	}

	return "<uah_state_ledger>\nFacts uah read from the tool calls this summary replaces:\n" + strings.Join(sections, "\n") + "\n</uah_state_ledger>"
}

// sectionBytes scales a section's share even for a token count near
// the platform integer limit. No entry can exceed MaxInt bytes.
func sectionBytes(share, tokens int) int {
	whole, rest := tokens/ledgerShareTokens, tokens%ledgerShareTokens
	extra := rest * share / ledgerShareTokens
	if whole > (math.MaxInt-extra)/share {
		return math.MaxInt
	}

	return whole*share + extra
}

func changedEntries(changes []FileChange) []string {
	out := make([]string, 0, len(changes))
	for _, c := range changes {
		switch {
		case c.Deleted:
			out = append(out, c.Path+" (deleted)")
		case c.Created:
			out = append(out, fmt.Sprintf("%s (new, +%d)", c.Path, c.Added))
		default:
			out = append(out, fmt.Sprintf("%s (+%d −%d)", c.Path, c.Added, c.Removed))
		}
	}

	return out
}

func failingEntries(failed []FailedCommand) []string {
	out := make([]string, 0, len(failed))
	for _, c := range failed {
		entry := fmt.Sprintf("%#q exit %d", clip(oneLine(c.Command), 160), c.Exit)
		if tail := clipStart(oneLine(c.Tail), ledgerTailBytes); tail != "" {
			entry += ": " + tail
		}
		if c.Directory != "" {
			entry += " (in " + clipStart(oneLine(c.Directory), 180) + ")"
		}
		out = append(out, entry)
	}

	return out
}

// byDirectory groups entries that are paths (with an optional note after
// a space) by their directory, "dir/{a.go, b.go (+2 −1)}", ordered by each
// directory's newest entry, so a long list of files takes less room.
func byDirectory(entries []string) []string {
	var dirs []string
	files := map[string][]string{}
	for _, e := range entries {
		p, note, _ := strings.Cut(e, " ")
		dir, file := path.Split(p)
		if note != "" {
			file += " " + note
		}
		dirs = append(slices.DeleteFunc(dirs, func(d string) bool { return d == dir }), dir)
		files[dir] = append(files[dir], file)
	}
	out := make([]string, 0, len(dirs))
	for _, dir := range dirs {
		if f := files[dir]; len(f) == 1 {
			out = append(out, dir+f[0])
		} else {
			out = append(out, dir+"{"+strings.Join(f, ", ")+"}")
		}
	}

	return out
}

// fit joins the newest entries that fit in budget bytes, oldest first, and
// counts the ones left out.
func fit(entries []string, budget int) string {
	entries = slices.Clone(entries)
	for i := range entries {
		entries[i] = clip(entries[i], budget)
	}
	kept, used := 0, 0
	for _, e := range slices.Backward(entries) {
		if used+len(e)+2 > budget && kept > 0 {
			break
		}
		used += len(e) + 2
		kept++
	}
	out := strings.Join(entries[len(entries)-kept:], "; ")
	if left := len(entries) - kept; left > 0 {
		out = fmt.Sprintf("(%d earlier not listed) %s", left, out)
	}

	return out
}

// oneLine joins text's lines with " ⏎ " and trims it.
func oneLine(text string) string {
	return strings.Join(strings.Fields(strings.ReplaceAll(strings.TrimSpace(text), "\n", " ⏎ ")), " ")
}

// clipStart shortens text to at most n bytes from its end, with "…".
func clipStart(text string, n int) string {
	if len(text) <= n {
		return text
	}
	n = max(n, len("…"))
	cut := len(text) - n + len("…")
	for cut < len(text) && !utf8.RuneStart(text[cut]) {
		cut++
	}

	return "…" + text[cut:]
}

// clip shortens text to at most n bytes on a rune boundary, with "…". A
// budget under the marker's three bytes (a tiny UAH_LEDGER_TOKENS) leaves
// the marker alone.
func clip(text string, n int) string {
	if len(text) <= n {
		return text
	}
	n = max(n, len("…"))
	cut := n - len("…")
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}

	return text[:cut] + "…"
}
