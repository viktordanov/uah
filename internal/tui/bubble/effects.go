package bubble

import (
	"context"
	"errors"
	"fmt"

	"github.com/viktordanov/uah-core/run/core"
	"github.com/viktordanov/uah/internal/engine"

	"github.com/viktordanov/uah/internal/images"
	"github.com/viktordanov/uah/internal/models"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/internal/tui/state"
	"github.com/viktordanov/uah/internal/tui/term"
)

var (
	errNoSession   = errors.New("no session is open")
	errNoConfig    = errors.New("settings are not available here")
	errEmptyPrompt = errors.New("the MCP prompt returned no text")
)

// run turns an effect into a command that does its I/O off the update loop.
func (m Model) run(e state.Effect) term.Cmd { //nolint:gocyclo // a dispatch switch over a closed set; see docs/documentation/architecture.md
	sess := m.sess
	fail := func(err error) term.Msg { return state.Failed{Err: err} }
	withSession := func(fn func(*session.Session) error) term.Cmd {
		return m.calls.next(func() term.Msg {
			if sess == nil {
				return fail(errNoSession)
			}
			if err := fn(sess); err != nil {
				return fail(err)
			}

			return nil
		})
	}
	if cmd, ok := m.runImage(e); ok {
		return cmd
	}
	if cmd, ok := m.runReview(e); ok {
		return cmd
	}
	if cmd, ok := m.runHistory(e); ok {
		return cmd
	}
	if cmd, ok := m.runMCP(e); ok {
		return cmd
	}
	if cmd, ok := m.runLinks(e); ok {
		return cmd
	}
	if cmd, ok := m.runGraphics(e); ok {
		return cmd
	}
	if step, ok := e.(state.ContinueFind); ok {
		m.search.stop() // abandon previous matches while collecting a new snapshot

		return func() term.Msg { return step }
	}
	if e, ok := e.(state.EffFindInTranscript); ok {
		return m.findInTranscript(e)
	}
	ctx, store := m.ctx, m.deps.Images
	switch e := e.(type) {
	case state.EffSubmit:
		return withSession(func(s *session.Session) error {
			_, err := sendDraft(ctx, s, store, e.Text, session.SendAfterRun, e.Unstamped)
			return err
		})
	case state.EffSteer:
		return withSession(func(s *session.Session) error {
			_, err := sendDraft(ctx, s, store, e.Text, e.When, e.Unstamped)
			return err
		})
	case state.EffSteerQueued:
		return withSession(func(s *session.Session) error { _, err := s.SteerQueued(); return err })
	case state.EffShell:
		ctx := m.ctx

		return func() term.Msg { // not in m.calls: it runs until the command ends
			if sess == nil {
				return fail(errNoSession)
			}
			if _, err := sess.RunShell(ctx, e.Command); err != nil {
				return fail(err)
			}

			return nil
		}
	case state.EffInterrupt:
		return withSession(func(s *session.Session) error { return s.Interrupt() })
	case state.EffClear:
		return withSession(func(s *session.Session) error { return s.Clear() })
	case state.EffAgentLimit:
		return withSession(func(s *session.Session) error { return s.SetAgentLimit(e.Max) })
	case state.EffRewind:
		return withSession(func(s *session.Session) error { return s.Rewind(e.ID) })
	case state.EffCompact:
		return withSession(func(s *session.Session) error { return s.CompactWith(e.Focus) })
	case state.EffGoal:
		return withSession(func(s *session.Session) error { return runGoal(s, e) })
	case state.EffResolve:
		return withSession(func(s *session.Session) error { return s.Resolve(e.ID, e.Answer) })
	case state.EffAnswerQuestions:
		return withSession(func(s *session.Session) error { return s.AnswerQuestions(e.ID, e.Answers) })
	case state.EffSkipQuestions:
		return withSession(func(s *session.Session) error { return s.SkipQuestions(e.ID) })
	case state.EffSetSettings:
		return withSession(func(s *session.Session) error { _, err := s.SetSettings(e.Settings); return err })
	case state.EffWithdraw:
		return m.calls.next(func() term.Msg {
			if sess == nil {
				return fail(errNoSession)
			}
			ok, err := sess.Withdraw(e.ID)
			if err != nil {
				return fail(err)
			}
			if !ok {
				return nil // already sent
			}

			return withdrawnMsg{text: e.Text, origin: e.Origin}
		})
	case state.EffLoadSessions:
		return func() term.Msg {
			infos, err := m.deps.Sessions()
			if err != nil {
				return fail(err)
			}
			local := infos
			if m.deps.Cwd != "" {
				local = session.InDir(infos, m.deps.Cwd)
			}

			return state.SessionsLoaded{Sessions: infos, Local: local, All: m.deps.AllSessions || m.deps.Cwd == ""}
		}
	case state.EffLoadActivity:
		if m.deps.Activity == nil {
			return nil
		}

		return func() term.Msg {
			counts, err := m.deps.Activity()
			if err != nil {
				return fail(err)
			}

			return state.ActivityLoaded{Counts: counts}
		}
	case state.EffLoadUsage:
		return m.loadUsage(e)
	case state.EffLoadCache:
		return m.loadCache(e)
	case state.EffLoadModels:
		if m.deps.Models == nil { // no list, so /model says so instead of loading forever
			return func() term.Msg {
				return state.ModelsLoaded{Catalog: models.Catalog{Provider: e.Provider, Origin: models.OriginNone}}
			}
		}

		return func() term.Msg { return state.ModelsLoaded{Catalog: m.deps.Models(m.ctx, e.Provider)} }
	case state.EffLoadFiles:
		dir := m.deps.Cwd

		return func() term.Msg { return state.FilesLoaded{Paths: workspaceFiles(m.ctx, dir)} }
	case state.EffLoadSkills:
		sess := m.sess

		return func() term.Msg {
			skills := []engine.Skill{}
			if sess != nil {
				skills = append(skills, sess.Skills()...)
			}

			return state.SkillsLoaded{Skills: skills}
		}
	case state.EffLoadConfig:
		if m.deps.Config == nil {
			return func() term.Msg { return state.ConfigLoaded{Err: errNoConfig} }
		}

		id := ""
		if sess != nil {
			id = sess.ID()
		}

		return func() term.Msg { return m.deps.Config(m.ctx, id) }
	case state.EffSaveConfig:
		if m.deps.SaveConfig == nil {
			return func() term.Msg { return state.ConfigSaved{Key: e.Key, Value: e.Value, Err: errNoConfig} }
		}

		// After the session calls before it, such as the save's own
		// EffSetSettings: the values loaded once it is saved are current.
		return m.calls.next(func() term.Msg {
			return state.ConfigSaved{Key: e.Key, Value: e.Value, Err: m.deps.SaveConfig(e.Key, e.Value)}
		})
	case state.EffListMCP:
		return func() term.Msg {
			if sess == nil {
				return fail(errNoSession)
			}
			servers, ok := sess.MCPServers()
			if mg := sess.MCP(); e.Verbose && mg != nil {
				ctx, cancel := context.WithTimeout(ctx, resourceListTimeout)
				defer cancel()
				refs := mg.Resources(ctx)
				for i := range servers {
					for _, r := range refs {
						if r.Server == servers[i].Name {
							servers[i].Resources = append(servers[i].Resources, r)
						}
					}
				}
			}

			return state.MCPListed{Servers: servers, Supported: ok, Verbose: e.Verbose}
		}
	case state.EffAdvisor:
		return m.calls.next(func() term.Msg { // in order with the messages, whose runs it decides
			if sess == nil {
				return fail(errNoSession)
			}
			if e.Ask {
				return askAdvisor(ctx, sess, store, e)
			}
			status, ok, err := sess.Advisor(e.Arg)
			st, _ := sess.AdvisorState()

			return state.AdvisorShown{Status: status, State: st, OK: ok, Err: err, Arg: e.Arg, Quiet: e.Quiet}
		})
	case state.EffContext:
		return func() term.Msg {
			if sess == nil {
				return fail(errNoSession)
			}
			u, ok := sess.ContextUsage()

			return state.ContextShown{Usage: u, OK: ok}
		}
	case state.EffOpenSession:
		return m.switchTo(e.ID)
	case state.EffStopShells:
		return func() term.Msg {
			if sess == nil {
				return fail(errNoSession)
			}
			var errs []error
			for _, id := range e.IDs {
				errs = append(errs, sess.StopShell(id))
			}
			if err := errors.Join(errs...); err != nil {
				return fail(err)
			}

			return nil
		}
	case state.EffViewAgent:
		return m.watchAgent(e.ID)
	case state.EffAgentSend:
		return m.sendToAgent(e.Text, e.When)
	case state.EffAgentSteerQueued:
		return m.steerAgentQueue()
	case state.EffAgentInterrupt:
		if w := m.watch; w != nil && w.Interrupt != nil {
			w.Interrupt()
		}

		return nil
	case state.EffCopySelection:
		return m.copySelection()
	case state.EffEditDraft:
		return m.editDraft(e.Text)
	case state.EffQuit:
		return m.calls.next(func() term.Msg {
			if sess != nil {
				_ = sess.Close()
			}

			return quitMsg{}
		})
	}

	return nil
}

// open opens a session and reports it with its history.
func (m Model) open(id string) term.Cmd {
	return func() term.Msg {
		if open := m.deps.OpenPaged; open != nil {
			s, page, err := open(m.ctx, id)
			if err != nil {
				return state.Failed{Err: fmt.Errorf("failed to open session: %w", err)}
			}

			return openedMsg{sess: s, history: page.Runs, older: page.Older, stats: page.OlderStats}
		}
		s, history, err := m.deps.Open(m.ctx, id)
		if err != nil {
			return state.Failed{Err: fmt.Errorf("failed to open session: %w", err)}
		}

		return openedMsg{sess: s, history: history}
	}
}

// switchTo closes the current session and opens another.
func (m Model) switchTo(id string) term.Cmd {
	sess := m.sess
	next := m.open(id)

	return m.calls.next(func() term.Msg {
		if sess != nil {
			_ = sess.Close()
		}

		return next()
	})
}

// runGoal changes the session's goal; the session reports the change.
func runGoal(s *session.Session, e state.EffGoal) error {
	var err error
	switch e.Op {
	case state.GoalOpSet:
		_, err = s.SetGoal(e.Text)
	case state.GoalOpEdit:
		_, err = s.EditGoal(e.Text)
	case state.GoalOpPause:
		_, err = s.PauseGoal()
	case state.GoalOpResume:
		_, err = s.ResumeGoal()
	case state.GoalOpClear:
		var had bool
		if had, err = s.ClearGoal(); err == nil && !had {
			err = errors.New("no goal to clear")
		}
	}

	return err
}

// askAdvisor is /advisor ask on the session: it sends the message while
// the advisor is on, checked and sent in one call so a session switched in
// between cannot get it, and otherwise says why not. The message steers
// the run under way only when that run has the tool and calls left; else
// it waits for the run's end, when the next run offers the tool.
func askAdvisor(ctx context.Context, sess *session.Session, store *images.Store, e state.EffAdvisor) term.Msg {
	st, ok := sess.AdvisorState()
	if !ok || !st.On {
		status, ok, err := sess.Advisor("")

		return state.AdvisorShown{Status: status, State: st, OK: ok, Err: err, Ask: true}
	}
	when := session.SendAfterRun
	if e.Steer && st.RunOffers {
		when = e.When
	}
	if _, err := sendDraft(ctx, sess, store, e.Text, when, e.Unstamped); err != nil {
		return state.Failed{Err: err}
	}

	return nil
}

// sendDraft sends the composer's message with the MCP resources its
// mentions name: as the user's, stamped up to where the resources start,
// unless it is a message taken back that no person wrote (unstamped).
func sendDraft(ctx context.Context, s *session.Session, store *images.Store, draft string, when session.When, unstamped bool) (core.UserInput, error) {
	text, n := withResources(ctx, s.MCP(), store, draft)
	if unstamped {
		return s.SendWithContext(text, len(text), when)
	}

	return s.SendUser(text, n, when)
}
