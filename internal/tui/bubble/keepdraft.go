package bubble

import (
	"slices"

	"github.com/viktordanov/uah/internal/images"
	"github.com/viktordanov/uah/internal/tui/state"
	"github.com/viktordanov/uah/internal/tui/term"
)

// keptDraft is what the user was writing when a subagent's questions came:
// the picker takes the composer for its answers and notes, so the draft
// waits aside until no question is left and the user is back where it was
// written. Model.kept holds one for each time questions took the
// composer: a draft started in an agent view while the main one still
// waits is kept too.
type keptDraft struct {
	// text is the draft with its images' tags, since an answer typed
	// meanwhile drops the images its text does not name.
	text string
	// shell is a shell command's draft: shell mode waits aside with it, so
	// the answer is never shown as a command.
	shell bool
	// session and view are where it was written: the session, and the
	// agent view ("": the main agent's), so it never comes back in another
	// session.
	session, view string
	// ended says the questions closed, and their answer left the composer.
	ended bool
	// unstamped is a draft that goes without the user's stamp
	// (state.RestoredDraft), which it stays when it comes back.
	unstamped bool
}

// shownAgent is the agent the composer talks to: the agent view's, or ""
// for the main agent.
func (m *Model) shownAgent() string {
	if m.st.View != nil {
		return m.st.View.ID
	}

	return ""
}

// asking is the draft kept for the questions that show now, if any.
func (m *Model) asking() *keptDraft {
	if n := len(m.kept); n > 0 && !m.kept[n-1].ended {
		return &m.kept[n-1]
	}

	return nil
}

// pendingID is the ID of the questions that show, or "".
func (m *Model) pendingID() string {
	if q, ok := m.st.PendingQuestions(); ok {
		return q.ID
	}

	return ""
}

// keepDraft puts the draft aside when a subagent's questions take the
// composer: they come, or follow other questions that left the user's text
// there (esc on the main agent's). prev is the ID of the questions that
// showed before ("": none).
func (m *Model) keepDraft(prev string) []term.Cmd {
	q, ok := m.st.PendingQuestions()
	switch {
	// A question arriving while /btw is being typed must never capture
	// that draft as the main agent's answer, either.
	case ok && q.ID != prev && m.asking() == nil && (q.AgentID != "" || !m.st.Shell && state.SideDraft(m.composer.Value())):
		m.kept = append(m.kept, keptDraft{
			text: images.Join(m.composer.Value(), m.st.Attached), shell: m.st.Shell, session: m.st.SessionID, view: m.shownAgent(),
			unstamped: m.st.DraftUnstamped(),
		})
		m.composer.Reset()
		m.setShell(false)
	case ok && q.ID != prev && prev != "" && m.asking() != nil:
		// Other questions follow ones that ended unanswered: the answer
		// begun for those is not theirs. The draft kept stays kept.
		m.composer.Reset()
		var effects []state.Effect
		m.st, effects = state.Reduce(m.st, state.DraftChanged{})

		return m.apply(effects)
	case !ok && m.asking() != nil:
		// The questions own what is left: an answer typed for questions
		// that ended unanswered is never sent, nor run as a command.
		m.asking().ended = true
		m.composer.Reset()
		var effects []state.Effect
		m.st, effects = state.Reduce(m.st, state.DraftChanged{})

		return m.apply(effects)
	}

	return nil
}

// restoreDraft gives a draft back as it was, the latest first, once the
// questions ended and the composer, empty, talks to the agent of the
// session it was written for.
func (m *Model) restoreDraft() []term.Cmd {
	if len(m.kept) == 0 { // before the composer's text, which costs a copy
		return nil
	}
	if _, asked := m.st.PendingQuestions(); asked || m.composer.Value() != "" {
		return nil
	}
	for i, kept := range slices.Backward(m.kept) {
		if !kept.ended || kept.session != m.st.SessionID || kept.view != m.shownAgent() {
			continue
		}
		m.kept = slices.Delete(m.kept, i, i+1)
		m.setShell(kept.shell)
		var effects []state.Effect
		m.st, effects = state.Reduce(m.st, state.DraftRestored{Text: kept.text, Unstamped: kept.unstamped})

		return m.apply(effects)
	}

	return nil
}

// onDraftResult takes what arrives for the composer's draft after it was
// asked for: a message withdrawn from the queue, an image read and stored,
// or one that failed. While a subagent's questions own the composer none
// is asked for, so one that arrives then was asked for before they came:
// it goes to the draft put aside, never to the answer.
func (m Model) onDraftResult(msg term.Msg) (term.Model, term.Cmd) {
	k := m.asking()
	switch msg := msg.(type) {
	case withdrawnMsg:
		if k != nil {
			k.text, k.unstamped = state.RestoredDraft(msg.text, msg.origin)
			k.shell = false

			return m, nil
		}

		return m.dispatch(state.DraftRestored{Text: msg.text, Origin: msg.origin, Message: true})
	case state.ImageAttached:
		if k != nil {
			k.text = state.AttachTo(k.text, msg.Image)

			return m, nil
		}
	case state.ImageFailed:
		if k != nil && msg.Text != "" {
			k.text, msg.Text = state.AppendTo(k.text, msg.Text), ""

			return m.dispatch(msg) // the notice
		}
	}

	return m.dispatch(msg)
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
