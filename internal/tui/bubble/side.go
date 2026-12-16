package bubble

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/tui/composer"
	"github.com/viktordanov/uah/internal/tui/render"
	"github.com/viktordanov/uah/internal/tui/state"
	"github.com/viktordanov/uah/internal/tui/term"
)

const (
	sideNoAnswer   = "No answer · check the model or login and retry"
	sideTooLong    = "Question too long · 4 KiB maximum"
	sideDraftBytes = engine.SideQuestionBytes + len("/btw") + utf8.UTFMax
	// Each undo step owns a copy of every line. A 4 KiB paste can
	// contain thousands of very short lines.
	sideUndoSteps = 4
)

// This panel is the only owner of the side chat. It is never a session,
// an agent view or a draft that the main composer can recall.
type sidePanel struct {
	chat    state.SideChat
	entry   composer.Composer
	frame   render.SideFrame
	pending string
	id      uint64
	cancel  context.CancelFunc
}

type sideReply struct {
	id            uint64
	text, warning string
}

func (m *Model) openSide(question string) term.Cmd {
	if m.sess == nil {
		m.st.ShowToast("Wait for the session to open before using /btw.", m.st.Now)
		return nil
	}
	m.closeSide()
	m.drawnApproval = &shownApproval{}
	m.side = &sidePanel{chat: m.st.NewSideChat(), entry: newComposer(m.cache.Styles())}
	m.side.entry.SetPrompt(2, firstRowPrompt("› "))
	m.side.entry.Placeholder = "Ask a side question"
	m.sizeSide()
	if question == "" {
		return nil
	}

	return m.askSide(question)
}

func (m *Model) closeSide() {
	if p := m.side; p != nil {
		if p.cancel != nil {
			p.cancel()
		}
		*p = sidePanel{}
		m.side = nil
	}
}

func (m *Model) syncSide(prev Model, msg term.Msg) {
	before, after := prev.st.Settings, m.st.Settings
	// SessionOpened can follow a startup prompt. Only compare settings
	// and transcript generations after the first session appeared.
	changed := prev.st.SessionID != "" && (prev.st.SessionID != m.st.SessionID || prev.st.TranscriptGen != m.st.TranscriptGen ||
		before.Provider != after.Provider || before.BaseURL != after.BaseURL || before.Model != after.Model)
	if prev.sess != m.sess || m.st.Quitting || prev.gen != m.gen || changed {
		m.closeSide()
		return
	}
	switch msg.(type) {
	case term.WindowSizeMsg, term.BackgroundColorMsg:
		m.sizeSide()
	}
}

func (m *Model) sizeSide() {
	p := m.side
	_, _, w, h := render.PeekRect(m.w, m.h)
	p.entry.SetWidth(max(1, w-4))
	p.entry.SetMaxHeight(max(1, min(6, h/4, h-4)))
	p.entry.SetStyles(composerStyles(m.cache.Styles()))
	p.frame.Width, p.frame.Height = m.w, m.h
	m.wrapSide()
}

func (m *Model) wrapSide() {
	p := m.side
	p.frame.Rows = m.cache.Styles().SideRows(p.chat, p.pending, p.entry.Width()+2)
	p.frame.ComposerHeight = p.entry.Height()
	p.scroll(len(p.frame.Rows))
}

func (p *sidePanel) scroll(delta int) {
	p.frame.Top = max(0, min(p.frame.Top+delta, len(p.frame.Rows)-p.frame.Visible()))
}

func (m *Model) askSide(question string) term.Cmd {
	p := m.side
	question = strings.TrimSpace(question)
	switch {
	case question == "" || p.cancel != nil:
		return nil
	case len(question) > engine.SideQuestionBytes:
		p.frame.Warning = sideTooLong
		return nil
	case state.SideCommand(question):
		p.frame.Warning = "Commands and forks are unavailable here"
		return nil
	case m.sideFlight != 0:
		p.entry.SetValue(question)
		p.frame.Warning = "Closing previous question · enter to retry"
		m.wrapSide()
		return nil
	}
	m.sideSerial++
	id := m.sideSerial
	ctx, cancel := context.WithCancel(m.ctx)
	m.sideFlight = id
	p.id, p.cancel, p.pending = id, cancel, strings.Clone(question)
	p.entry.Reset()
	p.entry.ForgetKills()
	p.entry.Placeholder = "Write a follow-up"
	p.frame.Warning = ""
	m.wrapSide()
	// Capture only the bounded request and its destination. A command
	// that captures Model would pin the entire scrollback until it returns.
	in, sess := p.chat.Input(p.pending), m.sess

	return func() term.Msg {
		defer cancel()
		answer, err := sess.AskSide(ctx, in)
		reply := sideReply{id: id}
		switch {
		case ctx.Err() != nil:
		case errors.Is(err, context.DeadlineExceeded):
			reply.warning = "Timed out · enter to retry"
		case err != nil || strings.TrimSpace(answer) == "" || len(answer) > engine.SideAnswerBytes:
			reply.warning = sideNoAnswer
		default:
			reply.text = answer
		}

		return reply
	}
}

func (m *Model) sideAnswered(r sideReply) {
	if m.sideFlight != r.id {
		return
	}
	m.sideFlight = 0
	p := m.side
	if p == nil || p.id != r.id {
		return
	}
	if !p.chat.Add(p.pending, r.text) {
		if r.warning == "" {
			r.warning = sideNoAnswer
		}
		if p.entry.Value() == "" {
			p.entry.SetValue(p.pending)
		}
	}
	p.cancel, p.pending, p.frame.Warning = nil, "", r.warning
	m.wrapSide()
}

// Side input is intercepted before all session shortcuts and paste paths,
// including an editor, image import, history, steering and command menus.
// The main run still advances. An approval can never take the next key
// while this panel is visible.
func (m *Model) sideInput(msg term.Msg) (term.Cmd, bool) {
	if r, ok := msg.(sideReply); ok {
		m.sideAnswered(r)
		return nil, true
	}
	p := m.side
	if p == nil {
		return nil, false
	}
	switch v := msg.(type) {
	case term.KeyPressMsg:
		return m.sideKey(v), true
	case term.PasteMsg:
		p.edit(composer.Key{}, v.Content)
	case term.MouseWheelMsg:
		switch v.Button {
		case term.MouseWheelUp:
			p.scroll(-wheelLines)
		case term.MouseWheelDown:
			p.scroll(wheelLines)
		}
	case term.MouseClickMsg, term.MouseReleaseMsg, term.MouseMotionMsg, edgeMsg:
	default:
		return nil, false
	}

	return nil, true
}

func (m *Model) sideKey(k term.KeyPressMsg) term.Cmd {
	p := m.side
	switch k.String() {
	case keyEsc, keyCtrlC:
		m.closeSide()
	case keyEnter, state.KeyCtrlEnter:
		return m.askSide(p.entry.Value())
	case keyPgUp, keyPgDown:
		n := max(1, p.frame.Visible()-1)
		if k.String() == keyPgUp {
			n = -n
		}
		p.scroll(n)
	case keyUp, keyDown:
		if p.entry.Value() != "" {
			p.edit(composer.Key{Name: k.String()}, "")
		} else if k.String() == keyUp {
			p.scroll(-1)
		} else {
			p.scroll(1)
		}
	default:
		p.edit(composer.Key{Name: k.String(), Text: k.Text}, "")
	}

	return nil
}

func (p *sidePanel) edit(key composer.Key, paste string) {
	old := p.entry.Value()
	if len(paste)+len(key.Text) > engine.SideQuestionBytes {
		p.frame.Warning = "Paste too long · 4 KiB maximum"
		return
	}
	if paste != "" {
		p.entry.Paste(paste)
	} else {
		// No external actions, including clipboard callbacks that could
		// arrive in a different conversation after this one is closed.
		p.entry.Press(key)
	}
	p.entry.KeepUndo(sideUndoSteps)
	if len(p.entry.Value()) > engine.SideQuestionBytes {
		p.entry.SetValue(old)
		p.frame.Warning = sideTooLong
	} else {
		p.frame.Warning = ""
	}
	p.frame.ComposerHeight = p.entry.Height()
	p.scroll(0)
}

// Recognize a pasted command before looking for image paths or building
// the composer's rune slices and per-line layout. A paste can complete
// a partially typed command, including its first question.
func (m *Model) inlineSide(draft, insert string) bool {
	if m.st.Shell {
		return false
	}
	if state.SideDraft(draft) {
		return true
	}
	at, _, selected := m.composer.Selection()
	if !selected {
		at = composer.Position{Row: m.composer.Line(), Col: m.composer.Column()}
	}
	for range at.Row {
		line, rest, _ := strings.Cut(draft, "\n")
		if strings.TrimSpace(line) != "" {
			return false
		}
		draft = rest
	}
	// Only the ASCII command prefix before the insertion point
	// matters. Quoting /btw inside ordinary text is unrestricted.
	const name = "/btw"
	trimmed := strings.TrimLeft(draft, " \t")
	n := max(0, at.Col-(len(draft)-len(trimmed)))
	if n > len(name) || !strings.HasPrefix(trimmed, name[:n]) {
		return false
	}
	if n == 0 {
		insert = strings.TrimSpace(insert)
	}
	// Include a whole separator rune, even when it takes several bytes.
	start := insert[:min(len(insert), len(name)-n+utf8.UTFMax)]

	return state.SideDraft(name[:n] + start)
}

func (m *Model) sideInsertTooLong(draft, insert string) bool {
	if len(insert) > sideDraftBytes || (!m.composer.HasSelection() && len(draft)+len(insert) > sideDraftBytes) {
		m.st.ShowToast(sideTooLong, m.st.Now)

		return true
	}

	return false
}

// Tabs can expand to several spaces. Check the sanitized draft as well
// as the raw paste, retaining the previous value on failure.
func (m *Model) keepSideDraft(before, after string) bool {
	question := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(after), "/btw"))
	if len(after) > sideDraftBytes || len(question) > engine.SideQuestionBytes {
		m.composer.SetValue(before)
		m.st.ShowToast(sideTooLong, m.st.Now)

		return false
	}
	m.composer.KeepUndo(sideUndoSteps)

	return true
}

func (m Model) sideView(v term.View) term.View {
	p := m.side
	f := p.frame
	f.Composer = p.entry.View()
	var x, y int
	v.Content, x, y = m.cache.Styles().SidePanel(v.Content, m.st, f)
	v.Cursor = nil
	if cx, cy, ok := p.entry.Cursor(); ok && x >= 0 && y >= 0 {
		v.Cursor = term.NewCursor(x+cx, y+cy)
	}
	// The panel obscures any underlying approval. Restart the normal
	// visible-frame check when the user returns.
	v.OnDraw, v.OnDrawFailed = nil, nil

	return v
}
