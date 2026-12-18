package state

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/session"
)

// AgentView is a subagent's live transcript, shown in place of the
// session's own while the session keeps running: St is reduced from the
// agent's events as the session's state is from its own.
type AgentView struct {
	ID, Nickname string
	St           *State
	// Gen changes each time a view opens, since a rebuilt transcript
	// reuses item keys: the renderer keys its cache on it.
	Gen int
}

// Messages and intents of the agent view.
type (
	// AgentViewOpened carries what the agent did so far: its runs from
	// before this process and its session's events since.
	AgentViewOpened struct {
		ID, Nickname string
		History      []session.LoadedRun
		Events       []core.Event
	}
	// AgentEvents are the viewed agent's next events.
	AgentEvents struct {
		ID     string
		Events []core.Event
	}
	// CloseAgentView returns to the session's own transcript (ctrl+o).
	CloseAgentView struct{}
	// SwitchAgent moves to the next (+1) or previous (-1) of the main
	// agent and its subagents, in the order they started, as Codex's
	// alt+→ and alt+← do.
	SwitchAgent struct{ Delta int }
)

// Effects of the agent view.
type (
	// EffViewAgent starts following an agent, by ID.
	EffViewAgent struct{ ID string }
	// EffCloseAgentView stops following it.
	EffCloseAgentView struct{}
	// EffCancelAgentView calls off a view still opening, and keeps the one
	// shown.
	EffCancelAgentView struct{}
	// EffAgentSend gives the viewed agent a message, as send_input does;
	// When says when it reaches the agent's live run, as for the main agent.
	EffAgentSend struct {
		ID, Text string
		When     session.When
	}
	// EffAgentSteerQueued sends the viewed agent's queued messages now,
	// in order (ctrl+enter on an empty composer).
	EffAgentSteerQueued struct{ ID string }
	// EffAgentInterrupt stops the viewed agent's current work.
	EffAgentInterrupt struct{ ID string }
)

func (EffViewAgent) effect()        {}
func (EffCloseAgentView) effect()   {}
func (EffCancelAgentView) effect()  {}
func (EffAgentSend) effect()        {}
func (EffAgentSteerQueued) effect() {}
func (EffAgentInterrupt) effect()   {}

// cmdAgentsName is the /agents command's name.
const cmdAgentsName = "agents"

// cmdAgents lists the subagents, or opens one's transcript by nickname or
// ID (prefix).
func cmdAgents(s *State, args string) []Effect {
	if args == "" {
		listAgents(s)

		return nil
	}
	for it := range s.EachAgent {
		if !strings.EqualFold(it.Name, args) && !strings.HasPrefix(it.Text, args) {
			continue
		}
		if !working(it) {
			s.notice(session.LevelInfo, fmt.Sprintf("%s is %s; its transcript: uah sessions show %s", it.Name, it.Detail, session.ShortID(it.Text)))

			return nil
		}

		return []Effect{EffViewAgent{ID: it.Text}}
	}
	s.notice(session.LevelError, fmt.Sprintf("no agent %q in this session (see /agents)", args))

	return nil
}

// agentNames are the nicknames /agents completes.
func (s State) agentNames() []string {
	var names []string
	for it := range s.EachAgent {
		if working(it) {
			names = append(names, it.Name)
		}
	}

	return names
}

// openAgentView shows the agent's transcript, rebuilt from what it did so
// far with the reducer the session's transcript uses.
func (s *State) openAgentView(e AgentViewOpened) {
	st := New(s.Now)
	st.NoToolGroups, st.NoPromptPin = s.NoToolGroups, s.NoPromptPin
	st.NoEditGroups, st.NoAdvisorGroups, st.NoAgentGroups, st.NoRunFolds = s.NoEditGroups, s.NoAdvisorGroups, s.NoAgentGroups, s.NoRunFolds
	st.SessionID = e.ID // the agent's session is open, even before it has runs
	st.Priority, st.Yolo, st.Details, st.ShowReasoning, st.Windows, st.Keys = s.Priority, s.Yolo, s.Details, s.ShowReasoning, s.Windows, s.Keys
	if len(e.History) > 0 {
		st, _ = Reduce(st, HistoryLoaded{SessionID: e.ID, Runs: e.History})
	}
	for _, ev := range e.Events {
		st, _ = Reduce(st, ev)
	}
	s.viewGen++
	s.View = &AgentView{ID: e.ID, Nickname: e.Nickname, St: &st, Gen: s.viewGen}
}

// onAgentView handles what the agent view takes over while it is open:
// the agent's events, messages (they go to the agent), esc (back to the
// session), and the view keys. Commands other than /agents and /quit
// belong to the session and wait until esc. It reports false for the rest,
// which the session's state handles.
func (s *State) onAgentView(ev any) ([]Effect, bool) {
	v := s.View
	switch e := ev.(type) {
	case AgentEvents:
		if e.ID == v.ID {
			for _, x := range e.Events {
				*v.St, _ = Reduce(*v.St, x)
			}
		}
	case CloseAgentView:
		s.View = nil

		return []Effect{EffCloseAgentView{}}, true
	case SwitchAgent:
		return s.switchAgent(e.Delta), true
	case Esc:
		return v.esc(s.Now), true
	case Submit, Steer:
		text, when := textOf(e)
		text = strings.TrimSpace(text)
		name, _, command := commandLine(text)
		switch {
		case text == "" && when != session.SendAfterRun && len(v.St.Queue) > 0: // a Steer
			v.St.Scroll = 0
			v.St.follow()

			return []Effect{EffAgentSteerQueued{ID: v.ID}}, true
		case text == "":
		case command && (name == cmdAgentsName || name == "quit" || name == "exit"):
			return nil, false
		case command:
			v.St.notice(session.LevelWarning, fmt.Sprintf("/%s is for the main agent; ctrl+o returns to it", name))
		default:
			v.St.Scroll = 0
			v.St.follow()

			return []Effect{EffAgentSend{ID: v.ID, Text: s.withImages(text), When: when}}, true
		}
	case ScrollBy, ScrollToBottom, Anchored, ToggleToolGroup:
		if !s.ViewShown() { // the session's screen, which a prompt shows over the view
			return nil, false
		}
		*v.St, _ = Reduce(*v.St, ev)
	case ToggleDetails:
		*v.St, _ = Reduce(*v.St, ev)
	default:
		return nil, false
	}

	return nil, true
}

// textOf is a Submit's or Steer's text, and when it reaches the agent's
// live run.
func textOf(ev any) (string, session.When) {
	switch e := ev.(type) {
	case Submit:
		return e.Text, session.SendAfterRun
	case Steer:
		return e.Text, e.When
	}

	return "", session.SendAfterRun
}

// switchAgent moves along the main agent and the subagents, in the order
// they started, wrapping around: the main agent is first.
func (s *State) switchAgent(delta int) []Effect {
	// Only working agents are stops; a finished one's answer is in the
	// main transcript, and uah sessions show prints its whole run.
	ids := []string{""}
	for it := range s.EachAgent {
		if working(it) {
			ids = append(ids, it.Text)
		}
	}
	if len(ids) == 1 && s.View == nil {
		s.notice(session.LevelInfo, "no subagent is working")

		return nil
	}
	at := 0
	if s.View != nil {
		at = max(slices.Index(ids, s.View.ID), 0)
	}
	next := ids[((at+delta)%len(ids)+len(ids))%len(ids)]
	if next == "" {
		s.View = nil

		return []Effect{EffCloseAgentView{}}
	}

	return []Effect{EffViewAgent{ID: next}}
}

// AgentKeysFree reports whether alt+← and alt+→ switch agents now, as the
// shell routes them (SwitchAgent): no approval, question, ctrl+r search,
// peek, find, or panel takes the keys, and the composer's draft is empty,
// so they do not move by a word.
func (s State) AgentKeysFree(draft string) bool {
	_, approval := s.PendingApproval()
	_, questions := s.PendingQuestions()

	return draft == "" && !approval && !questions && s.History.Search == nil && s.Peek == nil && s.Find == nil &&
		s.Config == nil && s.ModelPicker == nil
}

// esc in the agent view works as it does for the main agent: twice
// interrupts the agent while it works. ctrl+o returns to the main agent.
func (v *AgentView) esc(now time.Time) []Effect {
	st := v.St
	if st.Live == nil && !st.Busy {
		return nil
	}
	if !st.escArmed.IsZero() && now.Sub(st.escArmed) < confirmWindow {
		st.escArmed, st.Status = time.Time{}, ""

		return []Effect{EffAgentInterrupt{ID: v.ID}}
	}
	st.escArmed, st.Status = now, "press esc again to interrupt "+v.Nickname

	return nil
}

// AgentsRunning reports whether any subagent is working, so the clock keeps
// ticking for their spinners while the main agent is idle.
func (s *State) AgentsRunning() bool {
	for it := range s.EachAgent {
		if working(it) {
			return true
		}
	}

	return false
}

// working reports whether a subagent can be viewed: it is running or
// about to.
func working(it *Item) bool {
	return it.Detail == engine.AgentRunning || it.Detail == engine.AgentPendingInit
}

// Agents are copies of the session's subagents' items, in the order they
// started. EachAgent visits them without copying.
func (s *State) Agents() []Item {
	var out []Item
	for it := range s.EachAgent {
		out = append(out, *it)
	}

	return out
}

// EachAgent visits the session's subagents' items in the order they
// started, in place, for drawing a frame without copying each: a caller
// reads them and must not keep or change them.
func (s *State) EachAgent(yield func(*Item) bool) {
	var buf [96]byte
	for _, id := range s.agentIDs {
		// Look the key up without building a string for it.
		key := append(append(buf[:0], "agent:"...), id...)
		var it *Item
		if offset, ok := s.index.keys[string(key)]; ok {
			it = &s.Items[offset-s.index.first]
		} else {
			it = s.archive.agents[string(key)]
		}
		if it != nil && !yield(it) {
			return
		}
	}
}

// Working reports whether a subagent is running or about to: the ones the
// bottom of the screen shows and alt+arrows visit.
func Working(it *Item) bool { return working(it) }

// AgentLive reports whether a subagent works now: running or about to, and not
// as a loaded session saved it, since loading does not restart it.
func (s *State) AgentLive(it *Item) bool {
	return working(it) && (it.Agent == nil || !s.staleRun(*it.Agent))
}
