package bubble

import (
	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/tui/composer"
	"github.com/viktordanov/uah/internal/tui/state"
	"github.com/viktordanov/uah/internal/tui/term"
)

// Keys named in more than one mode.
const (
	keyEnter     = "enter"
	keyEsc       = "esc"
	keyCtrlN     = "ctrl+n"
	keyCtrlC     = "ctrl+c"
	keyDown      = "down"
	keyUp        = "up"
	keyLeft      = "left"
	keyRight     = "right"
	keyCtrlP     = "ctrl+p"
	keyCtrlR     = "ctrl+r"
	keyBackspace = "backspace"
	keyAltLeft   = "alt+left"
	keyAltB      = "alt+b"
	keyPgUp      = "pgup"
	keyPgDown    = "pgdown"
	keyShiftUp   = "shift+up"
)

// onKey maps keys to intents. The send keys (state.SendIntent): while the
// agent works, ctrl+enter gives it the message now, enter after its next
// tool call, and tab at the end of the run. Shift+enter, alt+enter, and
// ctrl+j add a line.
func (m Model) onKey(msg term.KeyPressMsg) (term.Model, term.Cmd) { //nolint:gocyclo // a dispatch switch over a closed set; see docs/documentation/architecture.md
	if m.st.Peek != nil && m.st.Mode == state.ModeChat {
		return m.onPeekKey(msg)
	}
	if m.st.Mode == state.ModePicker {
		return m.onPickerKey(msg)
	}
	if _, ok := m.st.PendingApproval(); ok {
		return m.onApprovalKey(msg)
	}
	if q, ok := m.st.PendingQuestions(); ok {
		draft := m.composer.Value()
		if intent := questionIntent(msg.String(), draft, q.Typing()); intent != nil {
			switch intent.(type) {
			case state.QuestionMove, state.QuestionSwitch, state.QuestionAnswer:
				if state.SideDraft(draft) {
					m.st.ShowToast("Clear the /btw draft before answering a main question.", m.st.Now)

					return m, m.afterChange()
				}
			}

			return m.dispatch(intent)
		}
		switch msg.String() {
		case keyPgUp, keyPgDown, keyShiftUp, "shift+down":
			return m.scrollKey(msg.String()) // the transcript shown under the questions
		case "!", "/", "@":
			if q.Typing() {
				return m.typeKey(msg) // text, not shell mode or the menu
			}
		}
		if !q.Typing() {
			return m, nil // the options take no text, so no key starts an answer by accident
		}
		if msg.String() == keyCtrlC { // with text: clears the answer, never a panel the questions cover
			m.composer.Reset()

			return m.dispatch(state.DraftChanged{})
		}
		// The answer: never a panel the questions cover, nor a key that
		// changes the composer's mode (backspace leaves shell mode).
		return m.typeKey(msg)
	}
	if m.st.Config != nil {
		return m.onConfigKey(msg)
	}
	if m.st.ModelPicker != nil {
		return m.onModelPickerKey(msg)
	}
	if m.st.Find != nil {
		return m.onFindKey(msg)
	}
	if m.st.Backtrack != nil {
		if intent := backtrackIntent(msg.String()); intent != nil {
			return m.dispatch(intent)
		}
		// Any other key cancels, and then does what it does.
		model, cancel := m.dispatch(state.BacktrackCancel{})
		next, cmd := model.(Model).onKey(msg) //nolint:forcetypeassert // dispatch returns a Model

		return next, term.Batch(cancel, cmd)
	}
	if m.st.History.Search != nil {
		return m.onSearchKey(msg)
	}
	draft := m.composer.Value()
	if !m.st.Shell && state.SideDraft(draft) {
		switch msg.String() {
		case "ctrl+v", "alt+v", keyCtrlR:
			return m, nil
		}
	}
	if intent := menuIntent(m.st, msg.String(), draft); intent != nil {
		return m.dispatch(intent)
	}
	switch msg.String() {
	case keyEnter, state.KeyCtrlEnter, state.KeyTab:
		intent := m.st.SendIntent(msg.String(), draft)
		if intent == nil && msg.String() != state.KeyTab {
			return m, nil
		}
		if intent != nil {
			if trimmed(draft) != "" {
				m.composer.Reset()
			}

			return m.dispatch(intent)
		}
	case keyEsc:
		return m.dispatch(state.Esc{Empty: draft == ""})
	case keyCtrlC:
		if draft != "" {
			m.composer.Reset()

			return m.dispatch(state.DraftCleared{Draft: draft}) // ↑ brings it back; drops its images
		}

		return m.dispatch(state.Quit{})
	case "up":
		if draft == "" && len(m.st.Queue) > 0 {
			return m.dispatch(state.EditLastQueued{})
		}
		if m.st.Recalls(draft, m.atEdge(), false) {
			return m.dispatch(state.RecallOlder{})
		}
		// The terminal's wheel arrives as ↑ and ↓ when the mouse is not
		// reported: ↑ on the composer's first row scrolls the transcript,
		// as there is nowhere above to move the cursor.
		if m.onFirstRow() {
			return m.scroll(1)
		}
	case keyDown:
		if m.st.Recalls(draft, m.atEdge(), true) {
			return m.dispatch(state.RecallNewer{})
		}
		if m.onLastRow() {
			return m.scroll(-1)
		}
	case keyPgUp, keyPgDown, keyShiftUp, "shift+down":
		return m.scrollKey(msg.String())
	case "end":
		if draft == "" {
			return m.dispatch(state.ScrollToBottom{})
		}
	case keyAltLeft, "alt+right", keyAltB, "alt+f":
		// On an empty composer they switch agents, as in Codex; with a
		// draft they move by a word, as option+← and option+→ do in a
		// macOS text field (terminals send alt+← and alt+→, or alt+b and
		// alt+f), so the cursor goes where the composer says.
		if draft == "" {
			delta := 1
			if k := msg.String(); k == keyAltLeft || k == keyAltB {
				delta = -1
			}

			return m.dispatch(state.SwitchAgent{Delta: delta})
		}
	case "ctrl+v", "alt+v":
		// Paste the clipboard's image, as Codex and Claude Code do on
		// macOS and Linux; text pastes arrive as a bracketed paste.
		return m.dispatch(state.PasteImage{})
	case keyBackspace:
		if draft == "" {
			return m.dispatch(state.LeaveShell{}) // shell mode ends; nothing to delete
		}
		m.eatPlaceholder()
	case "ctrl+o":
		// In any agent view, back to the main agent; on the main view a
		// subagent's questions take it (questionIntent).
		if m.st.ViewShown() {
			return m.dispatch(state.CloseAgentView{})
		}
	case "shift+tab":
		return m.dispatch(state.CycleMode{})
	case "alt+,":
		return m.dispatch(state.StepEffort{Delta: -1})
	case "alt+.":
		return m.dispatch(state.StepEffort{Delta: 1})
	case "alt+e":
		return m.dispatch(state.CycleAdaptive{})
	case "ctrl+s":
		return m.dispatch(state.OpenPicker{})
	case keyCtrlN:
		return m.dispatch(state.NewSession{})
	case "!":
		if draft == "" {
			return m.dispatch(state.EnterShell{})
		}
	case "ctrl+g":
		return m.dispatch(state.EditDraft{Draft: draft})
	case keyCtrlR:
		return m.dispatch(state.SearchOpen{Draft: draft})
	case "ctrl+t":
		return m.dispatch(state.ToggleDetails{})
	}

	return m.typeKey(msg)
}

// typeKey gives the key to the composer.
func (m Model) typeKey(msg term.KeyPressMsg) (term.Model, term.Cmd) {
	draft := m.composer.Value()
	side := m.inlineSide(draft, msg.Text)
	if side && msg.Text != "" && m.sideInsertTooLong(draft, msg.Text) {
		return m, m.afterChange()
	}
	action := m.composer.Press(composer.Key{Name: msg.String(), Text: msg.Text})
	var cmd term.Cmd
	if !side {
		cmd = m.composerAction(action)
	}
	if next := m.composer.Value(); next != draft {
		if side {
			m.composer.ForgetKills()
		}
		if !m.st.Shell && state.SideDraft(next) && !m.keepSideDraft(draft, next) {
			return m, m.afterChange()
		}
		model, effects := m.dispatch(state.DraftChanged{Draft: next})

		return model, term.Batch(cmd, effects)
	}

	return m, cmd
}

// questionIntent maps a key while the agent's questions show. On the
// options: ↑↓ choose, a number picks, n notes the chosen option, enter
// answers, tab and shift+tab go between the questions, and esc (or ctrl+c)
// interrupts the run, or skips a subagent's questions. While the composer
// holds an answer of the user's own or a note (typing), letters and
// numbers type, ↑↓ leave the own answer (not a note), enter answers or
// keeps the note, and esc drops the note or interrupts (skips). ctrl+o
// opens the asking subagent's transcript under the questions, or goes
// back; on the options, alt+← goes back too. nil leaves the key to the
// composer.
func questionIntent(key, draft string, typing bool) any {
	switch key {
	case "ctrl+o":
		return state.QuestionAgent{}
	case keyUp, keyCtrlP:
		return state.QuestionMove{Delta: -1, Draft: draft}
	case keyDown, keyCtrlN:
		return state.QuestionMove{Delta: 1, Draft: draft}
	case keyEnter, state.KeyCtrlEnter:
		return state.QuestionAnswer{Draft: draft}
	case state.KeyTab:
		return state.QuestionSwitch{Delta: 1, Draft: draft}
	case "shift+tab":
		return state.QuestionSwitch{Delta: -1, Draft: draft}
	case keyEsc:
		return state.QuestionDismiss{}
	case keyCtrlC:
		if draft == "" {
			return state.QuestionDismiss{}
		}
	}
	if typing {
		return nil
	}
	switch key {
	case "n":
		return state.QuestionNote{}
	case keyAltLeft, keyAltB:
		return state.QuestionAgent{Back: true}
	}
	if len(key) == 1 && key[0] >= '1' && key[0] <= '9' {
		return state.QuestionPick{Number: int(key[0] - '0')}
	}

	return nil
}

// backtrackIntent maps a key while an earlier message is selected: ↑, ←,
// and k select an earlier message, ↓, →, and j a later one, enter goes
// back to it, / searches the transcript, and esc and ctrl+c cancel. nil means the key cancels and
// does what it does.
func backtrackIntent(key string) any {
	switch key {
	case keyUp, keyLeft, "k":
		return state.BacktrackMove{Delta: -1}
	case keyDown, keyRight, "j":
		return state.BacktrackMove{Delta: 1}
	case keyEnter:
		return state.BacktrackSelect{}
	case "/":
		return state.FindOpen{}
	case keyEsc, keyCtrlC:
		return state.BacktrackCancel{}
	}

	return nil
}

// A burst of keys can be drained between frames. A key intended
// for a withdrawn prompt cannot authorize its unseen successor.
func (m Model) currentApprovalKey(a state.Approval, msg term.KeyPressMsg) bool {
	shown := m.drawnApproval

	return !msg.Ambiguous && !msg.IsRepeat &&
		shown != nil && shown.frame == m.approvalFrame(a) &&
		(msg.ReceivedAt.IsZero() || msg.ReceivedAt.After(shown.since))
}

// onApprovalKey answers the approval overlay: y approves, s approves and
// allows the proposed prefix, a approves and always allows the MCP tool,
// w approves and allows writes to the offered directory for the session,
// n, esc, and ctrl+c decline. For a Mac app, s and a instead
// select session or permanent access. Enter confirms the selected scope.
func (m Model) onApprovalKey(msg term.KeyPressMsg) (term.Model, term.Cmd) {
	a, _ := m.st.PendingApproval()
	key := msg.String()
	if key == "n" || key == keyEsc || key == keyCtrlC {
		return m.dispatch(state.Answer{Answer: approval.Decline})
	}
	if !m.currentApprovalKey(a, msg) {
		// A correction we cannot accept must still disarm the old choice.
		// Otherwise a later Enter could confirm a broader grant.
		if a.Selected != "" && (key == "y" || key == "s" || key == "a" || key == "p" || key == "w") {
			return m.dispatch(state.SelectAccess{})
		}
		return m, nil
	}

	return m.onApprovalPage(a, key)
}

// Only the last page offers affirmative choices. Going back disarms
// the selection so a later Enter cannot confirm it by accident.
func (m Model) onApprovalPage(a state.Approval, key string) (term.Model, term.Cmd) {
	page, last := m.currentApprovalPage(), m.cache.LastApprovalPage(a, m.w, m.h)
	switch {
	case key == keyPgDown && page < last:
		m.approvalID, m.approvalPage = a.ID, page+1
		return m, nil
	case key == keyPgUp && page > 0:
		m.approvalID, m.approvalPage = a.ID, page-1
		return m.dispatch(state.SelectAccess{})
	case page != last:
		return m, nil
	}
	if (a.ComputerUse || a.Confirm) && key == keyEnter && a.Selected != "" {
		return m.dispatch(state.Answer{Answer: a.Selected})
	}
	choice := approvalChoice(a, key)
	if a.Confirm || a.ComputerUse {
		return m.dispatch(state.SelectAccess{Scope: choice})
	}
	if choice != "" {
		return m.dispatch(state.Answer{Answer: choice})
	}

	return m, nil
}

func approvalChoice(a state.Approval, key string) approval.Answer {
	switch {
	case key == "y":
		return approval.Approve
	case a.ComputerUse:
		if key == "s" && a.ComputerAccess.Session {
			return approval.ApproveAppSession
		}
		if key == "a" && a.ComputerAccess.Always {
			return approval.ApproveAppAlways
		}
	case (key == "s" || key == "p") && len(a.Prefix) > 0:
		return approval.ApprovePrefix
	case key == "a" && a.MCPTool != "":
		return approval.ApproveTool
	case key == "w" && a.GrantRoot != "":
		return approval.ApproveGrant
	}

	return ""
}

func (m Model) onPickerKey(msg term.KeyPressMsg) (term.Model, term.Cmd) {
	switch key := msg.String(); key {
	case keyUp, keyCtrlP:
		return m.dispatch(state.PickerMove{Delta: -1})
	case keyDown, keyCtrlN:
		return m.dispatch(state.PickerMove{Delta: 1})
	case keyEnter:
		return m.dispatch(state.PickerChoose{})
	case keyCtrlC:
		if m.st.SessionID == "" {
			return m.dispatch(state.Quit{}) // the startup picker: quit, as Codex does
		}

		return m.dispatch(state.PickerCancel{})
	case keyEsc:
		return m.dispatch(state.PickerCancel{})
	case keyBackspace:
		return m.dispatch(state.PickerType{Text: "\b"})
	case "tab":
		return m.dispatch(state.PickerToggleAll{})
	case keyLeft, keyRight:
		return m.dispatch(state.PickerCategory{Reviews: key == keyRight})
	}
	if msg.Text != "" {
		return m.dispatch(state.PickerType{Text: msg.Text})
	}

	return m, nil
}

// wheelLines is how far one mouse wheel step scrolls.
const wheelLines = 3

func (m Model) onWheel(msg term.MouseWheelMsg) (term.Model, term.Cmd) {
	lines := wheelLines
	switch msg.Button {
	case term.MouseWheelUp:
	case term.MouseWheelDown:
		lines = -wheelLines
	default:
		return m, nil
	}
	model, cmd := m.scroll(lines)
	if m.scrollingSelection() {
		// The text under the mouse moved: the selection follows it.
		m = model.(Model) //nolint:forcetypeassert // scroll returns a Model
		m.View()
		next, drag := m.drag(msg.X, msg.Y)

		return next, term.Batch(cmd, drag)
	}

	return model, cmd
}

// scrollKey scrolls the transcript shown: half a window for pgup and
// pgdown, a line for shift+↑ and shift+↓.
func (m Model) scrollKey(key string) (term.Model, term.Cmd) {
	page := max(m.h/2, 1)
	switch key {
	case keyPgUp:
		return m.scroll(page)
	case keyPgDown:
		return m.scroll(-page)
	case keyShiftUp:
		return m.scroll(1)
	}

	return m.scroll(-1)
}

func (m Model) scroll(lines int) (term.Model, term.Cmd) {
	return m.scrollStep(state.ScrollBy{Lines: lines})
}

func (m Model) scrollStep(move state.ScrollBy) (term.Model, term.Cmd) {
	if move.Lines == 0 || !m.st.CanScrollTranscript() || m.approvalCoversTranscript() {
		return m, nil
	}
	// With more history, let the renderer walk the whole step. Its
	// anchor report includes any rows past the loaded edge.
	if move.Lines > 0 && (m.st.ViewShown() || m.st.OlderRuns == 0 && !m.st.HasColdHistory()) {
		m.View() // refresh after a burst of wheel events
		// Test whether the first row is visible. Its distance from
		// the bottom can change without leaving any room to scroll up.
		if m.cache.MaxScroll() >= 0 {
			return m, nil
		}
	}

	return m.dispatch(move)
}

// menuIntent maps a key to a menu intent while the menu is open, or nil.
func menuIntent(st state.State, key, draft string) any {
	if !st.MenuOpen(draft) {
		return nil
	}
	switch key {
	case "tab":
		return state.MenuAccept{Draft: draft}
	case keyEnter:
		return state.MenuEnter{Draft: draft}
	case keyUp, keyCtrlP:
		return state.MenuMove{Draft: draft, Delta: -1}
	case keyDown, keyCtrlN:
		return state.MenuMove{Draft: draft, Delta: 1}
	case keyEsc:
		return state.MenuClose{Draft: draft}
	}

	return nil
}

// onConfigKey drives the /config panel: ↑↓ choose, enter or space change,
// ← → cycle back and forth, esc closes (or stops typing a value).
func (m Model) onConfigKey(msg term.KeyPressMsg) (term.Model, term.Cmd) {
	editing := m.st.Config.Editing
	switch msg.String() {
	case keyUp, keyCtrlP:
		return m.dispatch(state.ConfigMove{Delta: -1})
	case keyDown, keyCtrlN:
		return m.dispatch(state.ConfigMove{Delta: 1})
	case keyEnter:
		return m.dispatch(state.ConfigEnter{})
	case keyEsc, keyCtrlC:
		return m.dispatch(state.ConfigEsc{})
	case keyLeft:
		if !editing {
			return m.dispatch(state.ConfigChange{Delta: -1})
		}
	case keyRight:
		if !editing {
			return m.dispatch(state.ConfigChange{Delta: 1})
		}
	case "space":
		if !editing {
			return m.dispatch(state.ConfigChange{Delta: 1})
		}
	case keyBackspace:
		return m.dispatch(state.ConfigType{Text: "\b"})
	}
	if editing && msg.Text != "" {
		return m.dispatch(state.ConfigType{Text: msg.Text})
	}

	return m, nil
}

// onModelPickerKey drives the /model picker: ↑↓ choose, enter picks the
// model or applies the effort, esc goes back to the models or closes.
func (m Model) onModelPickerKey(msg term.KeyPressMsg) (term.Model, term.Cmd) {
	switch msg.String() {
	case keyUp, keyCtrlP:
		return m.dispatch(state.ModelPickMove{Delta: -1})
	case keyDown, keyCtrlN:
		return m.dispatch(state.ModelPickMove{Delta: 1})
	case keyEnter:
		return m.dispatch(state.ModelPickEnter{})
	case keyEsc, keyCtrlC:
		return m.dispatch(state.ModelPickEsc{})
	}

	return m, nil
}

// onFirstRow reports whether the composer's cursor is on its first visual
// row, so ↑ has no line to move to.
func (m Model) onFirstRow() bool {
	return m.composer.Line() == 0 && m.composer.LineInfo().RowOffset == 0
}

// onLastRow reports whether the cursor is on the composer's last visual
// row, so ↓ has no line to move to.
func (m Model) onLastRow() bool {
	info := m.composer.LineInfo()

	return m.composer.Line() == m.composer.LineCount()-1 && info.RowOffset >= info.Height-1
}
