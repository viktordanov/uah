// Package persistent is Codex's persistent mode as data: the developer
// messages that turn it on and off, the time budget of each root turn with
// its renewal, the adaptation of the catalog's texts to uah's tools, and
// what a compaction keeps of them. It does no I/O and imports no uah
// package. The session sends the messages (internal/session, persistent.go)
// and the engine sends the effort (internal/engine/embedded, variant).
//
// Adapted from OpenAI Codex (Apache-2.0), main d5532b08a1:
// codex-rs/core/src/context/world_state/persistent_mode.rs (the messages,
// their notices, and the budget's states), codex-rs/core/src/session/
// time_reminder.rs (the deadline and its renewal), and codex-rs/core/src/
// context/current_time_reminder.rs (the time format).
package persistent

import (
	"strings"
	"time"
)

// Codex's texts, word for word (persistent_mode.rs).
const (
	modeOpen  = "<persistent_mode>"
	modeClose = "</persistent_mode>"
	// ReplacementNotice starts instructions that replace earlier ones.
	ReplacementNotice = "These persistent-mode instructions replace all previously provided persistent-mode instructions."
	// RemovalNotice turns the mode off.
	RemovalNotice = "The previously provided persistent-mode instructions no longer apply."
	// BudgetOffNotice ends the last turn's budget when the mode is off.
	BudgetOffNotice = "The previous reasoning budget and deadline no longer apply."

	budgetOpen    = "<developer_instructions>"
	budgetClose   = "</developer_instructions>"
	renewalSuffix = " This replaces the previous task deadline."
	deadlineSlot  = "{{ deadline }}"
)

// Mode is a model's persistent mode, its texts adapted to uah (Adapt).
type Mode struct {
	// Instructions go in <persistent_mode> while the mode is on.
	Instructions string
	// Budget is each root turn's time budget (nil: none).
	Budget *Budget
}

// Budget is Codex's PersistentTurnBudget: the instructions that open each
// root turn in <developer_instructions>, the deadline's sentence, how long
// a turn has, and how often its deadline renews (0: never).
type Budget struct {
	Instructions     string
	DeadlineTemplate string
	Duration         time.Duration
	Refresh          time.Duration
}

// FormatDeadline is a deadline as Codex writes it
// (CurrentTimeReminder::formatted_time): "2026-12-13 09:30:00 UTC".
func FormatDeadline(t time.Time) string { return t.UTC().Format("2006-01-02 15:04:05") + " UTC" }

// ModeMessage turns the mode on with instructions; replace says earlier
// instructions may still be in the context (Codex's replacement notice).
func ModeMessage(instructions string, replace bool) string {
	if replace {
		instructions = ReplacementNotice + "\n\n" + instructions
	}

	return modeOpen + "\n" + instructions + "\n" + modeClose
}

// RemovalMessage turns the mode off.
func RemovalMessage() string { return ModeMessage(RemovalNotice, false) }

// deadlineMessage is the budget's deadline sentence for the deadline.
func (b Budget) deadlineMessage(deadline time.Time) string {
	return strings.ReplaceAll(b.DeadlineTemplate, deadlineSlot, FormatDeadline(deadline))
}

// Message opens a turn: the budget's instructions and the deadline.
func (b Budget) Message(deadline time.Time) string {
	return budgetOpen + b.Instructions + budgetClose + "\n\n" + b.deadlineMessage(deadline)
}

// Renewal moves the turn's deadline.
func (b Budget) Renewal(deadline time.Time) string {
	return budgetOpen + b.deadlineMessage(deadline) + renewalSuffix + budgetClose
}

// Kind is what a developer message is to the mode.
type Kind int

// The kinds of message.
const (
	KindNone Kind = iota
	// KindMode turns the mode on, or replaces its instructions.
	KindMode
	// KindRemoved turns it off.
	KindRemoved
	// KindBudget opens a turn's budget.
	KindBudget
	// KindRenewal moves the turn's deadline.
	KindRenewal
	// KindBudgetOff ends the budget.
	KindBudgetOff
)

// Parse says what a developer message is to the mode, with its
// instructions for KindMode (without a replacement notice) and KindBudget.
func Parse(text string) (Kind, string) {
	if body, ok := strings.CutPrefix(text, modeOpen+"\n"); ok {
		body, ok = strings.CutSuffix(body, "\n"+modeClose)
		switch {
		case !ok:
			return KindNone, ""
		case body == RemovalNotice:
			return KindRemoved, ""
		}
		body, _ = strings.CutPrefix(body, ReplacementNotice+"\n\n")

		return KindMode, body
	}
	if text == BudgetOffNotice {
		return KindBudgetOff, ""
	}
	body, ok := strings.CutPrefix(text, budgetOpen)
	if !ok {
		return KindNone, ""
	}
	if strings.HasSuffix(body, renewalSuffix+budgetClose) {
		return KindRenewal, ""
	}
	if instructions, _, ok := strings.Cut(body, budgetClose+"\n\n"); ok {
		return KindBudget, instructions
	}

	return KindNone, ""
}

// Kept are the persistent-mode messages that a compaction keeps of the
// developer messages it covers, in Codex's full form as a fresh context
// renders them (WorldState::render_full): the instructions, without a
// replacement notice, while the mode is on, and the last budget's
// instructions with the last deadline, a renewal's included, while a
// budget holds. Nothing for a mode or a budget turned off.
func Kept(texts []string) []string {
	var mode, budget, deadline string
	budgetOn := false
	for _, text := range texts {
		switch kind, body := Parse(text); kind {
		case KindMode:
			mode = text
			if body != "" {
				mode = ModeMessage(body, false)
			}
		case KindRemoved:
			mode = ""
		case KindBudget:
			budget, budgetOn = body, true
			_, deadline, _ = strings.Cut(text, budgetClose+"\n\n")
		case KindRenewal:
			deadline = strings.TrimSuffix(strings.TrimPrefix(text, budgetOpen), renewalSuffix+budgetClose)
		case KindBudgetOff:
			budgetOn = false
		case KindNone:
		}
	}
	var out []string
	if mode != "" {
		out = append(out, mode)
	}
	if budgetOn {
		out = append(out, budgetOpen+budget+budgetClose+"\n\n"+deadline)
	}

	return out
}
