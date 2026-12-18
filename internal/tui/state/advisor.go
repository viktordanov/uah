package state

import (
	"strings"

	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/session"
)

type (
	// EffAdvisor asks the session to apply /advisor's argument ("" only
	// shows the advisor). Ask is /advisor ask: the session checks the
	// advisor is on and then sends Text, the message that tells the agent
	// to call it, in the same call; Steer sends it to the run under way
	// at When, as the steer key that sent the command does, when that run
	// has the tool and calls left; else it waits for the run's end.
	// Quiet is an argument held until the session opened, which /advisor
	// already answered: only an error shows then.
	EffAdvisor struct {
		Arg   string
		Ask   bool
		Text  string
		Steer bool
		When  session.When
		Quiet bool
		// Unstamped: the question came from a draft no person wrote.
		Unstamped bool
	}
	// AdvisorShown is what the session says the advisor is then; OK is
	// false when the engine has none. Ask is /advisor ask's refusal, as
	// a sent message needs no answer. Before the session opens, the
	// configuration answers, and Pending says the argument applies once it
	// opens.
	AdvisorShown struct {
		Status  string
		State   engine.AdvisorState
		OK      bool
		Err     error
		Arg     string
		Ask     bool
		Quiet   bool
		Pending bool
	}
)

func (EffAdvisor) effect() {}

func cmdAdvisor(s *State, args string) []Effect {
	args = strings.TrimSpace(args)
	if fields := strings.Fields(args); len(fields) > 0 && fields[0] == "ask" {
		return []Effect{s.askAdvisor(strings.TrimSpace(strings.TrimPrefix(args, "ask")))}
	}

	return []Effect{EffAdvisor{Arg: args}}
}

// onAdvisor shows the advisor's state, or why /advisor could not change
// it, and sends /advisor ask's message; ok is false for any other event.
func (s *State) onAdvisor(ev any) ([]Effect, bool) {
	e, ok := ev.(AdvisorShown)
	if !ok {
		return nil, false
	}
	switch {
	case e.Err != nil:
		s.notice(session.LevelError, "/advisor: "+e.Err.Error())
	case !e.OK:
		s.notice(session.LevelInfo, "/advisor needs the embedded engine")
	case e.Quiet:
	case e.Ask:
		s.notice(session.LevelError, "/advisor ask: "+askRefusal(e))
	case strings.TrimSpace(e.Arg) == "" && e.State.None:
		s.notice(session.LevelInfo, "advisor: none is set up\n"+advisorGuide(e.State))
	case strings.TrimSpace(e.Arg) == "":
		s.notice(session.LevelInfo, e.Status+"\n"+advisorGuide(e.State))
	case e.Pending:
		s.notice(session.LevelInfo, e.Status+"; applies when the session opens")
	default:
		s.notice(session.LevelInfo, e.Status)
	}

	return nil, true
}

// askRefusal says why /advisor ask cannot ask: none is set up, or what
// keeps it off.
func askRefusal(e AdvisorShown) string {
	if e.State.None {
		return "no advisor is set up; /advisor shows how to set one up"
	}

	return "the advisor is " + strings.TrimPrefix(e.Status, "advisor: ") // "off (why)"
}

// askAdvisor is /advisor ask's effect: an ordinary message that tells the
// agent to call the advisor now, with the question's images, so it shows
// in the transcript and the agent goes on with the advice. Sent with a
// steer key, it steers as that key sends a message; with tab, or while
// idle, it goes after the run, or starts one.
func (s *State) askAdvisor(question string) EffAdvisor {
	text := "Call the advisor now for a second opinion on where things stand, then go on with its advice in mind."
	if question != "" {
		text = "Call the advisor now for a second opinion on this: " + question + "\nThen go on with its advice in mind."
	}
	s.toBottom()

	e := EffAdvisor{Ask: true, Text: s.withImages(text), Unstamped: s.draftUnstamped}
	s.draftUnstamped = false
	if s.steering != nil && (s.Busy || s.Live != nil) {
		e.Steer, e.When = true, *s.steering
	}

	return e
}

// advisorGuide is what /advisor adds to the status: how the advisor is
// used while it is on, or how to set one up while there is none.
func advisorGuide(st engine.AdvisorState) string {
	switch {
	case st.On:
		lines := []string{
			"The agent calls it on its own at key moments: before it commits to an approach, when it is stuck, and before it says it is done.",
			"/advisor ask [question] makes the agent call it now.",
		}
		if st.PickModel {
			return strings.Join(append(lines, "/advisor off turns it off for this session; /advisor <model> [effort] picks another model."), "\n")
		}

		return strings.Join(append(lines, "/advisor off turns it off for this session."), "\n")
	case st.None:
		lines := []string{"An advisor is a stronger model, or a program, that the agent asks for a second opinion at key moments."}
		if st.PickModel {
			lines = append(lines, "/advisor <model> [effort] picks a model for this session.")
		} else {
			lines = append(lines, "On the openai-codex provider, /advisor <model> [effort] picks a model for a session.")
		}

		return strings.Join(append(lines, "To set one up for every session, ask the agent: it knows how from the uah-customization skill."), "\n")
	}

	return "/advisor ask works once it is on."
}
