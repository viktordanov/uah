package state

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/images"
	"github.com/viktordanov/uah/internal/session"
)

const (
	// confirmWindow is how long a first Esc or Ctrl+C waits for the second.
	confirmWindow = 2 * time.Second
)

// Reduce applies an event or intent. It takes ownership of s: callers keep
// only the returned state, which lets items update in place.
func Reduce(s State, ev any) (State, []Effect) {
	recorded := s.remember(ev) // before shell mode or the images change
	if _, ok := ev.(DraftCleared); ok {
		ev = DraftChanged{}
	}
	s, effects := reduce(s, ev)
	s.follow()
	s.fitHistory()
	if len(s.unlinked) > 0 {
		effects = append(effects, s.resolveLinks()...)
	}
	s.noteThumbs()
	if g := s.Graphics; len(g.dropped) > 0 || len(g.queued) > 0 && !g.sending {
		effects = append(effects, s.showImages()...)
	}

	return s, append(effects, recorded...)
}

func reduce(s State, ev any) (State, []Effect) {
	if s.onGraphics(ev) {
		return s, nil
	}
	if effects, ok := s.onFirst(ev); ok {
		return s, effects
	}
	if s.onReview(ev) {
		return s, nil
	}
	if s.View != nil {
		if effects, ok := s.onAgentView(ev); ok {
			return s, effects
		}
	}
	if effects, ok := s.onBacktrack(ev); ok {
		return s, effects
	}
	if effects, ok := s.onPrompts(ev); ok {
		return s, effects
	}
	switch e := ev.(type) {
	case Tick:
		s.Now = e.Now
		s.expireConfirmations()
		s.expireToast()
		if s.View != nil {
			s.View.St.Now = e.Now
			s.View.St.expireConfirmations()
		}

		return s, nil
	case SwitchAgent:
		return s, s.switchAgent(e.Delta)
	case AgentViewOpened:
		s.openAgentView(e)

		return s, nil
	case AgentEvents:
		return s, nil // a view that closed meanwhile
	case SelectAccess:
		s.selectAccess(e)

		return s, nil
	case Answer:
		return s.answer(e)
	case ContextShown:
		s.onContextView(e)

		return s, nil
	case core.Event:
		s.onEvent(e)

		return s, s.usageAfter(e)
	}
	if s.onUsage(ev) {
		return s, nil
	}

	return reduceControls(s, ev)
}

// Keep the indirect calls here so that streaming events and ticks can
// update their state without moving a copy to the heap.
func reduceControls(s State, ev any) (State, []Effect) {
	for _, on := range []func(*State, any) ([]Effect, bool){
		(*State).onQuestions, (*State).onAdvisor, (*State).onCache,
		(*State).onImages, (*State).onEditor, (*State).onConfig, (*State).onModelPicker,
		(*State).onMenu, (*State).onHistory, (*State).onKeys,
	} {
		if effects, ok := on(&s, ev); ok {
			return s, effects
		}
	}

	return s.onIntent(ev)
}

func (s *State) onEvent(ev core.Event) { //nolint:gocyclo // a dispatch switch over a closed set; see docs/documentation/architecture.md
	switch e := ev.(type) {
	case session.SessionOpened:
		if e.ID != s.SessionID {
			s.resetTranscript()
		}
		s.AskerView, s.Finishing = "", false
		s.SessionID, s.Resumed, s.Engine, s.Settings = e.ID, e.Resumed, e.Engine, e.Settings
		s.Queue, s.Live, s.Busy, s.Quitting, s.Approvals, s.Questions, s.Reviewing, s.Goal = nil, nil, false, false, nil, nil, "", nil
	case session.InstructionsLoaded:
		s.Files = e.Files
	case session.QuestionsAsked:
		s.askQuestions(e)
	case session.InputQueued:
		s.Queue = append(s.Queue, Queued{ID: e.Input.ID, Text: e.Input.Text, AfterTool: e.AfterTool})
		s.Busy, s.Finishing = true, false
	case session.InputSent:
		s.Finishing = false
		s.notePending(e.IDs)
		for _, id := range e.IDs {
			i := slices.IndexFunc(s.Queue, func(q Queued) bool { return q.ID == id })
			if i < 0 {
				continue
			}
			q := s.Queue[i]
			s.Queue = slices.Delete(s.Queue, i, i+1)
			s.put(Item{Kind: KindUser, Key: "msg:" + q.ID, Text: images.Display(q.Text), Raw: q.Text, Input: InputSent})
		}
	case session.InputDelivered:
		s.update("msg:"+e.ID, func(it *Item) { it.Input = InputDelivered })
		delete(s.pending, e.ID)
	case session.InputFailed:
		for _, id := range e.IDs {
			if !s.update("msg:"+id, func(it *Item) { it.Input = InputFailed }) {
				s.Queue = slices.DeleteFunc(s.Queue, func(q Queued) bool { return q.ID == id })
			}
		}
		s.notice(session.LevelError, "not delivered: "+e.Reason)
		if !s.unreadOnly(e.IDs) { // a run's unread input leaves its end alone
			s.ended = failed("not delivered: " + e.Reason)
		}
	case session.InputWithdrawn:
		s.Queue = slices.DeleteFunc(s.Queue, func(q Queued) bool { return q.ID == e.ID })
	case session.SettingsChanged:
		s.settingsChanged(e)
	case session.HookRan:
		s.live().Aside = nil
		switch e.Outcome {
		case "ok":
			s.notice(LevelDebug, fmt.Sprintf("hook %s · %s · %s", e.Event, e.Command, e.Duration.Round(time.Millisecond)))
		case "blocked":
			s.notice(session.LevelWarning, fmt.Sprintf("%s hook blocked: %s", e.Event, e.Reason))
		case "running":
			s.live().Aside = &Wait{What: "Running " + e.Event + " hook · " + s.shownCommand(e.Command), Since: e.At}
		default:
			s.notice(session.LevelWarning, fmt.Sprintf("%s hook %s: %s", e.Event, e.Outcome, e.Reason))
		}
	case session.Idle:
		s.Busy, s.Finishing, s.Live, s.unread = false, false, nil, nil
	case session.Notice:
		if e.Message == compactingNext {
			// The compaction's own line follows; a saved session has only
			// that, so this one goes in the group of calls as it does.
			s.routine(e.Level, e.Message)

			break
		}
		s.notice(e.Level, e.Message)
		if e.StartFailed {
			s.ended = failed(e.Message) // a run that could not start, also one for injected messages alone
		}
	default:
		if !s.onGoalEvent(ev) && !s.onEngineEvent(ev) {
			s.onRunEvent(ev)
		}
	}
}

func (s *State) finishRun(r core.Result) {
	s.update("run:"+r.Request.RunID, func(it *Item) {
		it.Status, it.Wall, it.Tokens = r.Status, r.Wall, r.Stats.Tokens.InputTokens+r.Stats.Tokens.OutputTokens
	})
	if !s.update("done:"+r.Request.RunID, func(it *Item) { it.Status, it.Wall = r.Status, r.Wall }) {
		s.put(Item{Kind: KindFinish, Key: "done:" + r.Request.RunID, RunID: r.Request.RunID, Status: r.Status, Started: r.StartedAt, Wall: r.Wall})
	}
	// The run's calls and turns come after its own item, and an earlier
	// run's were stopped when it ended, so a replay of many runs scans each
	// run's items once; with no item for the run, it scans them all.
	for i, _ := s.index.at("run:" + r.Request.RunID); i < len(s.Items); i++ {
		it := &s.Items[i]
		if it.Kind == KindTool && (it.Tool == ToolRunning || it.Tool == ToolCalled) {
			if it.group != nil {
				s.stopCommands(it.group)
				continue
			}
			it.Tool, it.Detail = ToolStopped, "stopped"
			s.edited(i)
		}
		if it.Kind == KindTurn && it.Pending {
			it.Pending = false
			s.edited(i)
		}
	}
	if r.Status != core.StatusRunning {
		s.foldRun(r.Request.RunID)
		if s.Find != nil {
			s.revealFolded(s.Find.Key()) // the match the search is on stays in view
		}
		if s.Selection != nil {
			sel := *s.Selection
			for _, at := range []*TextPos{&sel.Anchor, &sel.Head} {
				s.revealFolded(at.Key) // and so does a selection
				if i, ok := s.index.at(at.Key); ok {
					if f := s.RunFold(&s.Items[i]); f != nil && f.First == at.Key {
						at.Line++ // under the fold's row, which its item draws first
					}
				}
			}
			s.Selection = &sel
		}
	}
	s.Totals.Runs++
	s.Totals.Add(r.Stats)
	if s.replayed != nil {
		s.replayed.Runs++
		s.replayed.Add(r.Stats)
	}
	s.Live, s.Finishing = nil, s.Busy
	s.endRun(r)
}

func (s *State) onIntent(ev any) (State, []Effect) { //nolint:gocyclo // a dispatch switch over a closed set; see docs/documentation/architecture.md
	switch e := ev.(type) {
	case Submit:
		text := strings.TrimSpace(e.Text)
		if text == "" {
			return *s, nil
		}
		if _, _, ok := commandLine(text); ok {
			return s.command(text)
		}
		s.approvalSeen = false
		s.toBottom()

		return *s, []Effect{EffSubmit{Text: s.withImages(text)}}
	case Steer:
		text := strings.TrimSpace(e.Text)
		if text == "" && len(s.Queue) > 0 {
			s.toBottom()

			return *s, []Effect{EffSteerQueued{}} // an empty composer sends the queue now
		}
		if _, _, ok := commandLine(text); ok || text == "" {
			s.steering = &e.When
			next, effects := s.onIntent(Submit{Text: e.Text})
			next.steering = nil

			return next, effects
		}
		s.toBottom()

		return *s, []Effect{EffSteer{Text: s.withImages(text), When: e.When}}
	case Esc:
		if !s.Busy && !s.ShellRunning() && !s.ReviewRunning() {
			return *s, nil
		}
		if (s.Live != nil && !s.Live.Stopping.IsZero()) || (!s.escArmed.IsZero() && s.Now.Sub(s.escArmed) < confirmWindow) {
			effects := s.interrupt() // once stopping, one esc forces the stop

			return *s, effects
		}
		s.escArmed, s.Status = s.Now, "press esc again to interrupt"

		return *s, nil
	case Quit:
		shells := s.RunningShells()
		if (!s.Busy && shells == 0) || (!s.quitArmed.IsZero() && s.Now.Sub(s.quitArmed) < confirmWindow) {
			s.Quitting, s.Status = true, "stopping…"

			return *s, []Effect{EffQuit{}}
		}
		s.quitArmed, s.Status = s.Now, quitHint(s.Busy, shells)

		return *s, nil
	case EditLastQueued:
		if len(s.Queue) == 0 {
			return *s, nil
		}
		last := s.Queue[len(s.Queue)-1]

		return *s, []Effect{EffWithdraw{ID: last.ID, Text: last.Text}}
	case ToggleDetails:
		s.Details = !s.Details
	case ToggleToolGroup:
		s.toggleToolGroup(e)
	case ScrollBy:
		edge := 0
		if e.Edge {
			edge = e.Lines
		}
		s.scrollBy(e.Lines, edge)
	case ScrollToBottom:
		s.toBottom()
	case ContinueScroll:
		s.continueScroll()
	case Anchored:
		s.anchored(e)
	case HistoryResize:
		s.historyHeight = int(e)
	case StepEffort:
		return s.stepEffort(e.Delta)
	case CycleAdaptive:
		if s.SessionID == "" {
			return *s, nil
		}

		return *s, cmdAdaptive(s, "")
	case CycleMode:
		return s.cycleMode()
	case OpenPicker:
		return *s, []Effect{EffLoadSessions{}}
	case ActivityLoaded:
		s.notice(session.LevelInfo, Heatmap(e.Counts, s.Now, heatmapWeeks))
	case MCPListed:
		s.showMCP(e)
	case SessionsLoaded:
		s.Mode, s.Picker = ModePicker, Picker{Sessions: e.Sessions, Local: e.Local}
		s.Picker.scope(e.All, true)
	case PickerToggleAll:
		s.Picker.scope(!s.Picker.All, false)
	case PickerCategory:
		if len(s.Picker.reviews) > 0 && s.Picker.Reviews != e.Reviews {
			s.Picker.Reviews, s.Picker.Selected = e.Reviews, 0
		}
	case PickerMove:
		n := len(s.Picker.Filtered())
		if n > 0 {
			s.Picker.Selected = (s.Picker.Selected + e.Delta%n + n) % n
		}
	case PickerType:
		if e.Text == "\b" {
			if r := []rune(s.Picker.Filter); len(r) > 0 {
				s.Picker.Filter = string(r[:len(r)-1])
			}
		} else {
			s.Picker.Filter += e.Text
		}
		s.Picker.Selected = 0
	case PickerChoose:
		list := s.Picker.Filtered()
		if len(list) == 0 {
			return *s, nil
		}
		s.Mode = ModeChat
		if list[s.Picker.Selected].ID == s.SessionID {
			return *s, nil
		}

		return *s, []Effect{EffOpenSession{ID: list[s.Picker.Selected].ID}}
	case PickerCancel:
		s.Mode = ModeChat
		if s.SessionID == "" {
			return *s, []Effect{EffOpenSession{}} // nothing chosen at startup: start a new session
		}
	case HistoryLoaded:
		s.loadHistory(e)
	case HistoryPrepended:
		return s.prependHistory(e)
	case Failed:
		s.notice(session.LevelError, e.Err.Error())
		s.Quitting = false
	}

	return *s, nil
}

func (s *State) expireConfirmations() {
	for _, at := range []*time.Time{&s.escArmed, &s.quitArmed} {
		if !at.IsZero() && s.Now.Sub(*at) >= confirmWindow {
			*at, s.Status = time.Time{}, ""
		}
	}
}

// LevelDebug notices show only in the detailed view.
const LevelDebug = "debug"

func (s *State) notice(level, text string) {
	s.put(Item{Kind: KindNotice, Key: s.nextKey("notice"), Level: level, Text: text})
}

// routine adds a notice that joins the group of calls before it: a line
// about the agent's work that needs no action from the user.
func (s *State) routine(level, text string) string {
	key := s.nextKey("notice")
	s.put(Item{Kind: KindNotice, Key: key, Level: level, Text: text, Routine: true})

	return key
}

func (s *State) nextKey(prefix string) string {
	s.nextNoticeN++
	if s.replayPage != 0 {
		return fmt.Sprintf("%s:page%d:%d", prefix, s.replayPage, s.nextNoticeN)
	}

	return fmt.Sprintf("%s:%d", prefix, s.nextNoticeN)
}

func (s *State) resetTranscript() {
	if s.Find != nil || s.Backtrack != nil {
		s.Find, s.Backtrack, s.Status = nil, nil, ""
	}
	s.View, s.loadedWorkspace = nil, ""
	s.resetItems()
	s.Totals, s.Files, s.ContextUsed = Totals{}, nil, 0
	s.toBottom()
	s.OlderRuns, s.replayed, s.contextSet = 0, nil, false
	s.shells, s.untold, s.tells = nil, nil, nil // the session's own; switching stops the old session's
	s.ended, s.runErr, s.seen, s.stale, s.pending, s.unread = nil, "", nil, nil, nil, nil
	s.forgetImages()
}
