package review

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
)

// Kind is what a transcript entry is.
type Kind string

// The entry kinds. Only EntryUser is trusted.
const (
	// EntryUser is a user message, or the user's answers to the agent's
	// questions: the user's own words.
	EntryUser Kind = "user"
	// EntryCall is a tool call's arguments.
	EntryCall Kind = "call"
	// EntryResult is a tool call's short result, such as "exit 1", without
	// its output.
	EntryResult Kind = "result"
	// EntryContext is a user-role message the user did not write, such as
	// a compaction's summary or note, a report or a hook's reason: what the
	// agent read, untrusted.
	EntryContext Kind = "context"
	// EntryGoal is the objective of the thread's goal as the runtime last
	// restated it to the agent, such as after the user edited it during a
	// run. It is untrusted like context, but bounded as a user message is,
	// so a restriction in a long objective is not cut away; only the
	// newest is shown, since it supersedes the ones before.
	EntryGoal Kind = "goal"
)

// Entry is one entry of a session's transcript.
type Entry struct {
	Kind Kind
	// Tool is the tool's name, for a call or a result.
	Tool string
	Text string
	// cutAt is the limit already applied to Text. The omission marker
	// itself may push the stored text past that limit.
	cutAt int
}

func (l Limits) entryBytes(kind Kind) int {
	if kind == EntryUser || kind == EntryGoal {
		return l.UserMessageBytes
	}

	return l.CallBytes
}

// Bounded limits an entry to what a reviewer can see, leaving the full
// event intact for the session, the tools and the provider.
func (e Entry) Bounded(l Limits) Entry {
	limit := l.effective().entryBytes(e.Kind)
	if limit <= 0 || len(e.Text) <= limit || e.cutAt == limit {
		return e
	}
	text := strings.TrimSpace(e.Text)
	if len(text) <= limit {
		e.Text = strings.Clone(text) // release the surrounding whitespace
	} else {
		e.Text, e.cutAt = truncate(text, limit), limit
	}

	return e
}

// Transcript is what a session's reviews see of it, oldest first, numbered
// from 0 across the whole session: Entries[i] is entry Start+i. The session
// keeps only its latest entries, and its first user message (usually the
// task) apart when that is no longer among them.
type Transcript struct {
	Entries []Entry
	Start   int
	// Base changes when the transcript is no longer the previous one with
	// entries added, as after a /clear, a compaction or a rewind: a review
	// conversation then starts anew instead of sending a delta.
	Base uint64
	// First is the session's first user message, entry FirstAt, when it
	// fell out of Entries (FirstAt < Start); else nil.
	First   *Entry
	FirstAt int
	// Goal is the newest goal entry, entry GoalAt, when it fell out of
	// Entries (GoalAt < Start); else nil. It is the objective in force, so
	// it is kept like the first message.
	Goal   *Entry
	GoalAt int
}

// End is the number of the entry after the last.
func (t Transcript) End() int { return t.Start + len(t.Entries) }

// numbered is an entry with its number in the session.
type numbered struct {
	Entry

	at int
}

// since returns the entries from number from on, and how many before
// Start the session no longer keeps. A full transcript adds First and
// Goal; a delta adds each that is at from or later, since it was never
// sent.
func (t Transcript) since(from int, full bool) (entries []numbered, dropped int) {
	if t.First != nil && t.FirstAt < t.Start && (full || t.FirstAt >= from) {
		entries = append(entries, numbered{at: t.FirstAt, Entry: *t.First})
		dropped--
	}
	if t.Goal != nil && t.GoalAt < t.Start && (full || t.GoalAt >= from) {
		entries = append(entries, numbered{at: t.GoalAt, Entry: *t.Goal})
		slices.SortFunc(entries, func(a, b numbered) int { return cmp.Compare(a.at, b.at) })
		dropped--
	}
	if from < t.Start {
		dropped += t.Start - from
		from = t.Start
	}
	for i := from - t.Start; i < len(t.Entries); i++ {
		entries = append(entries, numbered{at: t.Start + i, Entry: t.Entries[i]})
	}

	return entries, max(dropped, 0)
}

// render writes the entries in Codex's numbered form within the budget:
// the newest user messages that fit, after the first when task is set (in
// a full transcript it is usually the task), and the newest tool entries
// that fit, and the newest goal entry. Each is cut in the middle when too
// long, and the left-out entries, with the dropped ones, are counted at the
// top.
func render(entries []numbered, dropped int, task bool, l Limits) string {
	lines := make([]string, len(entries))
	keep := make([]bool, len(entries))
	var users, tools []int // newest first
	goal := false
	for i := len(entries) - 1; i >= 0; i-- {
		lines[i] = line(entries[i], l)
		switch entries[i].Kind {
		case EntryUser:
			users = append(users, i)
		case EntryGoal:
			keep[i] = !goal // the objective in force; it bounds itself
			goal = true
		default:
			tools = append(tools, i)
		}
	}
	if task && len(users) > 0 {
		users = append([]int{users[len(users)-1]}, users[:len(users)-1]...)
	}
	used := 0
	for _, i := range users {
		if used+len(lines[i]) <= l.UserBytes {
			keep[i] = true
			used += len(lines[i])
		}
	}
	used = 0
	for n, i := range tools {
		if n == l.Calls || used+len(lines[i]) > l.CallsBytes {
			break
		}
		keep[i] = true
		used += len(lines[i])
	}
	var b strings.Builder
	omitted := dropped
	for i := range entries {
		if !keep[i] {
			omitted++
		}
	}
	if omitted > 0 {
		fmt.Fprintf(&b, "<omitted transcript_entries=\"%d\" reason=\"budget\" />\n", omitted)
	}
	for i, line := range lines {
		if keep[i] {
			b.WriteString(line)
		}
	}

	return b.String()
}

// OneLine escapes the line breaks of untrusted text, so it stays on one
// line of the rendered transcript.
func OneLine(text string) string { return oneLine.Replace(text) }

// oneLine escapes the line breaks of untrusted text.
var oneLine = strings.NewReplacer("\r\n", `\n`, "\n", `\n`, "\r", `\r`, "\u2028", `\u2028`, "\u2029", `\u2029`, "\u0085", `\u0085`)

// line is an entry as the reviewer reads it.
func line(e numbered, l Limits) string {
	text := e.Text
	if limit := l.entryBytes(e.Kind); e.cutAt == 0 || e.cutAt != limit {
		text = truncate(strings.TrimSpace(text), limit)
	}
	if e.Kind != EntryUser {
		// Everything but the user's words is untrusted: on one line, with
		// its tool's name, it cannot start an entry of its own, such as a
		// user line.
		text = oneLine.Replace(text)
	}
	tool := oneLine.Replace(e.Tool)
	switch e.Kind {
	case EntryUser:
		return fmt.Sprintf("[%d] user: %s\n", e.at+1, text)
	case EntryContext:
		return fmt.Sprintf("[%d] context: %s\n", e.at+1, text)
	case EntryGoal:
		return fmt.Sprintf("[%d] goal: %s\n", e.at+1, text)
	case EntryResult:
		return fmt.Sprintf("[%d] tool %s result: %s\n", e.at+1, tool, text)
	default:
		return fmt.Sprintf("[%d] tool %s call: %s\n", e.at+1, tool, text)
	}
}
