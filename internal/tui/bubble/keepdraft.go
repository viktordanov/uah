package bubble

import (
	"github.com/viktordanov/uah/internal/images"
	"github.com/viktordanov/uah/internal/tui/state"
	"github.com/viktordanov/uah/internal/tui/term"
)

// keptDraft is what the user was writing when a subagent's questions came:
// the picker takes the composer for its answers and notes, so the draft
// waits aside until no question is left and the user is back where it was
// written.
type keptDraft struct {
	// on says the questions took the composer, also from an empty draft.
	on bool
	// text is the draft with its images' tags, since an answer typed
	// meanwhile drops the images its text does not name.
	text string
	// shell is a shell command's draft: shell mode waits aside with it, so
	// the answer is never shown as a command.
	shell bool
	// view is the agent view it was written in ("": the main agent's).
	view string
	// ended says the questions closed, and their answer left the composer.
	ended bool
}

// shownAgent is the agent the composer talks to: the agent view's, or ""
// for the main agent.
func (m *Model) shownAgent() string {
	if m.st.View != nil {
		return m.st.View.ID
	}

	return ""
}

// keepDraft puts the draft aside when a subagent's questions come; asked
// is whether questions showed before.
func (m *Model) keepDraft(asked bool) []term.Cmd {
	q, ok := m.st.PendingQuestions()
	switch {
	case ok && !asked && q.AgentID != "" && !m.kept.on:
		m.kept = keptDraft{on: true, text: images.Join(m.composer.Value(), m.st.Attached), shell: m.st.Shell, view: m.shownAgent()}
		m.composer.Reset()
		m.setShell(false)
	case !ok && m.kept.on && !m.kept.ended:
		// The questions own what is left: an answer typed for questions
		// that ended unanswered is never sent, nor run as a command.
		m.kept.ended = true
		m.composer.Reset()
		var effects []state.Effect
		m.st, effects = state.Reduce(m.st, state.DraftChanged{})

		return m.apply(effects)
	}

	return nil
}

// restoreDraft gives the draft back as it was, once the questions ended
// and the composer, empty, talks to the agent it was written for.
func (m *Model) restoreDraft() []term.Cmd {
	if _, asked := m.st.PendingQuestions(); asked || !m.kept.ended || m.shownAgent() != m.kept.view || m.composer.Value() != "" {
		return nil
	}
	kept := m.kept
	m.kept = keptDraft{}
	m.setShell(kept.shell)
	var effects []state.Effect
	m.st, effects = state.Reduce(m.st, state.DraftRestored{Text: kept.text})

	return m.apply(effects)
}

// setShell turns shell mode on or off, with the composer's mark.
func (m *Model) setShell(on bool) {
	was := m.st.Shell
	if was == on {
		return
	}
	var intent any = state.LeaveShell{}
	if on {
		intent = state.EnterShell{}
	}
	m.st, _ = state.Reduce(m.st, intent)
	m.syncShell(was)
}
