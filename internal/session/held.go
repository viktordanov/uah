package session

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/codereview"
	"github.com/viktordanov/uah/internal/usershell"
)

// The held messages (a /review's hand-over, a `!` command's record, a goal
// note, a notification the run never read) go with the next run. They
// live in memory, so the sidecar keeps them too (Sidecar.Held): a session
// closed before its next message, such as `uah review`'s, gives them to
// the run after it resumes, as Codex records a review in the thread
// (ledger item 166).

// saveHeld keeps the held messages in the sidecar when they change; the
// loop calls it after each message it handles, and when it ends. The
// messages a starting run took count until it starts, since a failed
// start holds them again. Keeping new ones counts as activity, so the
// session is the latest for --last.
func (s *Session) saveHeld() {
	if s.sessionsDir == "" {
		return
	}
	var texts, ids []string
	for _, in := range slices.Concat(s.startHeld, s.held) {
		texts = append(texts, in.Text)
		id := ""
		if heldPrefix(in.ID) != "" {
			id = in.ID
		}
		ids = append(ids, id)
	}
	if slices.Equal(texts, s.savedHeld) && slices.Equal(ids, s.savedHeldIDs) {
		return
	}
	grew := len(texts) > len(s.savedHeld)
	err := updateSidecar(s.sessionsDir, s.id, func(sc *Sidecar) bool {
		sc.Held, sc.HeldIDs = texts, ids
		if grew {
			sc.LastActivity = time.Now().UTC()
		}

		return true
	})
	if err == nil {
		s.savedHeld, s.savedHeldIDs = texts, ids // else the next message, or the close, tries again
	}
	s.warnIf(err)
}

// Before review parents had their own source, uah review created a
// run sidecar with a handoff and no user turn. Never promote a child,
// an ordinary script or a chat containing an in-session /review.
func (sc *Sidecar) legacyReview() bool {
	return sc.Source == SourceRun && !sc.Review && sc.Parent == "" && sc.FirstPrompt == "" &&
		sc.LastSequence == 0 && slices.ContainsFunc(sc.Held, codereview.IsExitMessage)
}

// restoreHeld holds again the messages the session kept when it closed.
// They wait for the next message, as held messages do, and start no run;
// a review's hand-over says so in a notice (heldRoom).
func (s *Session) restoreHeld(sc Sidecar) {
	note := ""
	showReview := s.interactive && sc.LastSequence == 0 && (sc.Source == SourceReview || sc.legacyReview())
	ids := sc.heldIDs()
	for i, text := range sc.Held {
		id := ids[i]
		unmarked := id == "" || heldPrefix(id) == reportIDPrefix
		if id == "" {
			id = uuid.NewString()
		}
		if _, record := usershell.Parse(text); record && unmarked { // an older uah's
			id = shellIDPrefix + strings.TrimPrefix(id, reportIDPrefix)
		}
		s.held = append(s.held, core.UserInput{ID: id, Text: text})
		switch {
		case codereview.IsInterrupted(text):
			note = cmp.Or(note, reviewInterruptedNote)
		case codereview.IsExitMessage(text):
			note = reviewHeldNote
			// A CLI review has no parent run in the transcript. Show
			// the result on resume, without sending or consuming it.
			if showReview {
				if body := codereview.SavedText(text); body != "" {
					title := strings.Join(strings.Fields(codereview.Clean(sc.FirstPrompt)), " ")
					note = strings.TrimSpace("REVIEW  "+title) + "\n" + body + "\n\n" + reviewHeldNote
				}
			}
		}
	}
	s.savedHeld, s.savedHeldIDs = sc.Held, sc.HeldIDs
	if note != "" {
		s.emit(Notice{At: time.Now(), Level: LevelInfo, Message: note})
	}
}

// Shell records and review handoffs can contain arbitrary output. They
// do not carry the typed tool evidence of an injected notification.
const reportIDPrefix = "uah-report-"

// shellIDPrefix marks the reports that are records of the user's commands,
// which a clear drops.
const shellIDPrefix = reportIDPrefix + "shell-"

// IsReportID distinguishes a notification or captured output from a
// task, even when both were delivered with the same role and text.
func IsReportID(id string) bool {
	return strings.HasPrefix(id, InjectedIDPrefix) || strings.HasPrefix(id, reportIDPrefix)
}

// NoDiscoveryPrefix keeps the original opt-out when a rewind detaches
// a held task from the control message that governed its first delivery.
// It remains a user submission, including any hook boundary.
const NoDiscoveryPrefix = "uah-no-discovery-"

// DiscoverPaths reports whether this user input can name task rules.
func DiscoverPaths(id string) bool {
	return !IsReportID(id) && !strings.HasPrefix(id, goalRecordPrefix) && !strings.HasPrefix(id, NoDiscoveryPrefix)
}

// heldPrefix identifies origins that survive a rewind or reopen.
func heldPrefix(id string) string {
	if strings.HasPrefix(id, InjectedIDPrefix) {
		return InjectedIDPrefix
	}
	if strings.HasPrefix(id, shellIDPrefix) {
		return shellIDPrefix
	}
	if strings.HasPrefix(id, reportIDPrefix) {
		return reportIDPrefix
	}
	if strings.HasPrefix(id, goalRecordPrefix) {
		return goalRecordPrefix
	}
	prefix := ""
	if rest, ok := strings.CutPrefix(id, NoDiscoveryPrefix); ok {
		prefix, id = NoDiscoveryPrefix, rest
	}
	if strings.HasPrefix(id, goalTurnPrefix) {
		return prefix + goalTurnPrefix
	}
	if tail, ok := strings.CutPrefix(id, submittedPrefix); ok {
		if field, _, found := strings.Cut(tail, "-"); found {
			if n, err := strconv.Atoi(field); err == nil && n > 0 && strconv.Itoa(n) == field {
				return prefix + submittedPrefix + field + "-"
			}
		}
	}

	return prefix
}

// Rewind replays a cut message as new work. Reopening the session keeps
// that new identity until the message reaches a run that started.
func replayHeld(in core.UserInput) core.UserInput {
	return core.UserInput{ID: heldPrefix(in.ID) + uuid.NewString(), Text: in.Text, Origin: in.Origin}
}

// A partial parallel array cannot bind IDs to messages. Reject both
// occurrences of a repeated ID, even when their text is identical.
func (sc Sidecar) heldIDs() []string {
	ids := make([]string, len(sc.Held))
	if len(sc.HeldIDs) != len(ids) {
		return ids
	}
	first := make(map[string]int)
	for i, id := range sc.HeldIDs {
		prefix := heldPrefix(id)
		if prefix == "" {
			continue
		}
		u, err := uuid.Parse(id[len(prefix):])
		if err != nil || prefix+u.String() != id {
			continue
		}
		if j, seen := first[id]; seen {
			ids[j] = ""
			continue
		}
		first[id] = i
		ids[i] = id
	}

	return ids
}

// reviewHeldNote and reviewInterruptedNote say, on resume, that a
// review's findings wait, or that it was interrupted.
const (
	reviewHeldNote        = "the review's findings go to the agent with the next message"
	reviewInterruptedNote = "the agent learns with the next message that the review was interrupted"
)

// heldRoom is the room restoreHeld needs in Events beyond eventBuffer.
func heldRoom(sc Sidecar) int {
	if slices.ContainsFunc(sc.Held, codereview.IsExitMessage) {
		return 1
	}

	return 0
}

// The inbox keeps IDs across a steer, replay and rewind. Record the
// length before a hook can append to the message. Keep the provider's
// text unchanged, including the original blank lines and any images.
const submittedPrefix = "uah-submitted-"

func inputID(text string, n int, hooks bool) string {
	id := uuid.NewString()
	switch {
	case !validBoundary(text, n) || n == 0:
		return reportIDPrefix + id
	case hooks || n != len(text):
		return submittedPrefix + strconv.Itoa(n) + "-" + id
	default:
		return id
	}
}

// OriginUser stamps a message the user wrote (core.UserInput.Origin, then
// the stored input's and the request message's llm.Message.Origin): the
// whole text is the user's. OriginUser+":"+n says only its first n bytes
// are, and the rest, after a blank line, is uah's (a report or a hook's
// context). Only a message the user submitted gets one; the auto-reviewer
// trusts nothing else as the user's.
const OriginUser = "user"

// UserOrigin is the stamp for a message the user submitted whose first n
// bytes they wrote: none when they wrote none, and their span spelled out
// when explicit (hooks may still add context after it) or when it is not
// the whole text.
func UserOrigin(text string, n int, explicit bool) string {
	switch {
	case !validBoundary(text, n) || n == 0:
		return ""
	case explicit || n != len(text):
		return OriginUser + ":" + strconv.Itoa(n)
	default:
		return OriginUser
	}
}

// UserSpan is the part of a message its stamp says the user wrote; false
// when it has no user stamp, or one that does not fit its text.
func UserSpan(text, origin string) (string, bool) {
	if origin == OriginUser {
		return text, text != ""
	}
	field, ok := strings.CutPrefix(origin, OriginUser+":")
	if !ok {
		return "", false
	}
	n, err := strconv.Atoi(field)
	if err != nil || n <= 0 || strconv.Itoa(n) != field || !validBoundary(text, n) {
		return "", false
	}

	return text[:n], true
}

// ClipOrigin is a user stamp for the message's text cut to its first
// length bytes, such as without its pasted images' tag lines: the user's
// span no longer than the text.
func ClipOrigin(origin string, length int) string {
	field, ok := strings.CutPrefix(origin, OriginUser+":")
	if !ok {
		return origin
	}
	if n, err := strconv.Atoi(field); err == nil && n > length {
		return OriginUser + ":" + strconv.Itoa(length)
	}

	return origin
}

func validBoundary(text string, n int) bool {
	return n == 0 || n == len(text) || n > 0 && n < len(text) && strings.HasPrefix(text[n:], "\n\n")
}

// UserText returns only the original submission. Attached hook output,
// notifications and captured commands must never select a skill, an
// instruction source or a server, or serve as evidence of user consent.
func UserText(id, text string) string {
	n, limited := SubmissionBytes(id)
	if !limited {
		return text
	}
	if !validBoundary(text, n) {
		return ""
	}

	return text[:n]
}

// SubmissionBytes reports whether an input ID limits the user portion.
// A report or malformed boundary has no user bytes. The count alone is
// not proof of the separator. Validate it against the text with UserText.
func SubmissionBytes(id string) (int, bool) {
	id = strings.TrimPrefix(id, NoDiscoveryPrefix)
	if IsReportID(id) {
		return 0, true
	}
	tail, ok := strings.CutPrefix(id, submittedPrefix)
	if !ok {
		return 0, false
	}
	field, _, found := strings.Cut(tail, "-")
	n, err := strconv.Atoi(field)
	if !found || err != nil || n < 0 {
		return 0, true
	}

	return n, true
}

// scratchNotePrefix starts the note `uah sessions prune --scratch`
// holds for a session whose $TMPDIR it emptied (holdScratchNote).
const scratchNotePrefix = "uah: this session's $TMPDIR was emptied on "

// ScratchNote is the note for a session whose $TMPDIR was emptied at
// when: the agent reads it with the next message after a resume.
func ScratchNote(when time.Time) string {
	return scratchNotePrefix + when.Local().Format(time.DateOnly) +
		" (uah sessions prune --scratch). Files kept there before then are gone; create them again if you need them."
}

// holdScratchNote holds the note for the session's next run, as a report
// (reportIDPrefix), so it reaches the agent once and the session's
// recency stays (LastActivity). A later note replaces an earlier one the
// session has not read yet.
func (sc *Sidecar) holdScratchNote(when time.Time) {
	ids := sc.HeldIDs
	if len(ids) != len(sc.Held) {
		ids = make([]string, len(sc.Held)) // as heldIDs reads them
	}
	var held, heldIDs []string
	for i, text := range sc.Held {
		if !strings.HasPrefix(text, scratchNotePrefix) {
			held, heldIDs = append(held, text), append(heldIDs, ids[i])
		}
	}
	held, heldIDs = append(held, ScratchNote(when)), append(heldIDs, reportIDPrefix+uuid.NewString())
	sc.Held, sc.HeldIDs = held, heldIDs
}
