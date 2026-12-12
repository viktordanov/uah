package session

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/viktordanov/uagent/core"

	"github.com/viktordanov/uah/internal/codereview"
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
	var texts []string
	var injected []int
	for i, in := range slices.Concat(s.startHeld, s.held) {
		texts = append(texts, in.Text)
		if strings.HasPrefix(in.ID, InjectedIDPrefix) {
			injected = append(injected, i)
		}
	}
	if s.sessionsDir == "" || (slices.Equal(texts, s.savedHeld) && slices.Equal(injected, s.savedInjected)) {
		return
	}
	grew := len(texts) > len(s.savedHeld)
	err := updateSidecar(s.sessionsDir, s.id, func(sc *Sidecar) bool {
		sc.Held, sc.HeldInjected = texts, injected
		if grew {
			sc.LastActivity = time.Now().UTC()
		}

		return true
	})
	if err == nil {
		s.savedHeld, s.savedInjected = texts, injected // else the next message, or the close, tries again
	}
	s.warnIf(err)
}

// restoreHeld holds again the messages the session kept when it closed.
// They wait for the next message, as held messages do, and start no run;
// a review's hand-over says so in a notice (heldRoom).
func (s *Session) restoreHeld(sc Sidecar) {
	note := ""
	for i, text := range sc.Held {
		_, injected := slices.BinarySearch(sc.HeldInjected, i)
		s.held = append(s.held, heldInput(text, injected))
		switch {
		case codereview.IsInterrupted(text):
			note = cmp.Or(note, reviewInterruptedNote)
		case codereview.IsExitMessage(text):
			note = reviewHeldNote
		}
	}
	s.savedHeld, s.savedInjected = sc.Held, sc.HeldInjected
	if note != "" {
		s.emit(Notice{At: time.Now(), Level: LevelInfo, Message: note})
	}
}

// heldInput gives a replayed input a fresh ID without changing its
// origin. Older sidecars have no evidence of an injection.
func heldInput(text string, injected bool) core.UserInput {
	id := uuid.NewString()
	if injected {
		id = InjectedIDPrefix + id
	}

	return core.UserInput{ID: id, Text: text}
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
