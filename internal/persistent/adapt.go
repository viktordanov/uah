package persistent

import "strings"

// adaptation is one change to the catalog's text: old, where the text has
// it, becomes new. Each is in docs/design/persistent-mode.md with its
// reason.
type adaptation struct{ old, new string }

// instructionAdaptations change the mode's instructions. The first two are
// Codex's own placeholders (PersistentModeState::new, persistent_mode.rs),
// which its built-in template has and gpt-6.3-astra's catalog text does
// not; the others name Codex tools that uah does not have.
var instructionAdaptations = []adaptation{
	// No tool asks the user for approval asynchronously: Codex's value
	// when its approval request tool is off.
	{"{{ approval_request_channel }}", ""},
	// No asynchronous message tool: commentary is what Codex falls back to.
	{"{{ async_message_tool }}", "commentary"},
	{"use `functions.send_message_to_user_async` when available, or commentary otherwise,", "use commentary"},
	// No Up Next panel.
	{"Call `update_up_next` before sleep. Immediately before sleeping, set a concise casual first-person description of what you will do after waking; include history_summary only when meaningful progress occurred. Clear Up Next when active work resumes.\n\n", ""},
}

// budgetAdaptations change the budget's instructions: uah has no clock
// tool, and commands tell the time.
var budgetAdaptations = []adaptation{
	{"You can use clock.curr_time to check current time after long periods of thinking.", "You can run `date -u` to check the current time after long periods of thinking."},
}

func adapt(text string, changes []adaptation) string {
	for _, c := range changes {
		text = strings.ReplaceAll(text, c.old, c.new)
	}

	return text
}

// Adapt is a model's persistent mode from its catalog texts, trimmed as
// Codex trims them, with the changes uah's tools need; budget may be nil.
func Adapt(instructions string, budget *Budget) Mode {
	m := Mode{Instructions: adapt(strings.TrimSpace(instructions), instructionAdaptations)}
	if budget != nil && budget.Duration > 0 {
		b := *budget
		b.Instructions = adapt(b.Instructions, budgetAdaptations)
		m.Budget = &b
	}

	return m
}
