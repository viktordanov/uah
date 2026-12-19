// Package bubble is the shell around the TUI state and renderer, on term:
// it turns keys into intents, runs effects against the session, batches
// session events, and draws frames. Everything else lives in state and render.
package bubble

import (
	"context"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/history"
	"github.com/viktordanov/uah/internal/images"
	"github.com/viktordanov/uah/internal/images/clipboard"
	"github.com/viktordanov/uah/internal/models"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/internal/tui/composer"
	"github.com/viktordanov/uah/internal/tui/render"
	"github.com/viktordanov/uah/internal/tui/state"
	"github.com/viktordanov/uah/internal/tui/term"
	"github.com/viktordanov/uah/internal/usage"
	"github.com/viktordanov/uah/internal/usage/cachestats"
)

const (
	batchWindow  = 16 * time.Millisecond
	tickInterval = 100 * time.Millisecond
)

// Deps are what the TUI needs from the command that starts it.
type Deps struct {
	// Open opens a session: "" starts a new one, otherwise it resumes that ID.
	// It returns the saved runs of a resumed session.
	Open func(ctx context.Context, id string) (*session.Session, []session.LoadedRun, error)
	// OpenPaged takes precedence when a saved transcript can be read in pages.
	OpenPaged func(ctx context.Context, id string) (*session.Session, session.HistoryPage, error)
	// Sessions lists sessions for the picker.
	Sessions func() ([]session.Info, error)
	// Models lists the provider's models for /model (optional). It may call
	// the provider, so it runs off the update loop.
	Models func(ctx context.Context, provider string) models.Catalog
	// Activity counts recent runs per day for /status (optional).
	Activity func() (map[string]int, error)
	// SessionID is the session to open first ("" for a new one).
	SessionID string
	// Prompt, when set, is sent once the first session is open.
	Prompt string
	// Cwd scopes the picker to sessions of this directory, as Codex does.
	Cwd string
	// Picker opens the session picker first instead of a session.
	Picker bool
	// AllSessions starts the picker showing every directory.
	AllSessions bool
	// Details starts in the detailed view: turns, run dividers, and tokens.
	Details bool
	// NoToolGroups and NoPromptPin disable compact transcript features.
	NoToolGroups, NoPromptPin bool
	// NoEditGroups, NoAdvisorGroups and NoAgentGroups keep edits, advisor
	// calls and the agent tools' calls out of the groups of calls.
	NoEditGroups, NoAdvisorGroups, NoAgentGroups bool
	// NoRunFolds shows a finished run's work row by row.
	NoRunFolds bool
	// Mouse reports the mouse, so the wheel scrolls and a drag selects
	// transcript text; off, the terminal selects text and its wheel sends
	// ↑ and ↓.
	Mouse bool
	// Title shows idle, working, or waiting for an approval in the
	// terminal's title; off, uah leaves the title alone.
	Title bool
	// CopyText writes text to the system clipboard with its own tool, next
	// to OSC 52 (optional; internal/images/clipboard.WriteText).
	CopyText func(ctx context.Context, text string) error
	// Advisor answers /advisor before a session opens: it applies the
	// argument ("" shows the advisor) to the configuration the next
	// session opens with, and says what the advisor is then (optional;
	// without it, /advisor waits for the session).
	Advisor func(arg string) state.AdvisorShown
	// Config loads the effective configuration for /config: the user file
	// and each key's value and source for the open session, or "" with
	// none (optional). SaveConfig writes one key
	// to the user file, keeping its comments; a nil value removes it.
	Config     func(ctx context.Context, sessionID string) state.ConfigLoaded
	SaveConfig func(key string, value any) error
	// Version is uah's version, for the banner.
	Version string
	// Windows finds a model's context window in the model catalog, for the
	// footer's context meter (nil: the default window).
	Windows compaction.WindowLookup
	// Usage reads the subscription's usage for /status, the footer, and the
	// warnings (nil: none, as for a provider without usage).
	Usage usage.Reader
	// Cache reads a session's prompt cache accounting from its recorded
	// runs, for /usage and /status (optional; session.CacheStats).
	Cache func(id string) ([]cachestats.Attributed, error)
	// Now is the clock (default time.Now).
	Now func() time.Time
	// Images stores images pasted into the composer, and Clipboard reads
	// the clipboard's image for ctrl+v (optional; without them pasting an
	// image says it cannot).
	Images    *images.Store
	Clipboard clipboard.Reader
	// PasteText reads the clipboard's text, which ctrl+v pastes when the
	// clipboard holds no image (optional; clipboard.TextReader.ReadText).
	PasteText func(ctx context.Context) (string, error)
	// WritableRoots are the sandbox's extra writable roots, absolute; ctrl+g
	// checks that sandboxed commands cannot write its draft file.
	WritableRoots []string
	// Exec runs the editor for ctrl+g with the terminal released (default
	// term.Exec); tests run it directly.
	Exec func(term.ExecCommand, term.ExecCallback) term.Cmd
	// History is the prompt history file for ↑ and ctrl+r (nil: this
	// process's prompts only).
	History *history.File
	// FileLinks is what a click on a file path does, [tui] file_links:
	// "peek", "editor", "open", or "off" ("" too: no links).
	FileLinks string
	// NoSkillMentions turns the "$" menu of skill names off ([tui]
	// skill_mentions = false).
	NoSkillMentions bool
	// Terminal are the terminal's options from [tui]: synchronized output
	// inside tmux or screen, and blanks written as spaces.
	Terminal term.Options
	// Launch runs a program of its own for a file link, the system's
	// opener or a windowed editor, and waits for it (default: in a process
	// group of its own); tests catch the command.
	Launch func(ctx context.Context, args []string) error
}

// Model is the TUI's term.Model.
type Model struct {
	ctx   context.Context
	deps  Deps
	st    state.State
	cache *render.Cache
	// theme is the cache's theme, for what uah prints after the TUI.
	theme                  render.Theme
	composer               composer.Composer
	side                   *sidePanel
	sideSerial, sideFlight uint64
	w, h                   int
	approvalID             string
	approvalPage           int
	drawnApproval          *shownApproval
	// inset is the cells the agent view's frame takes on each side, which
	// the composer's width leaves out (fitComposer).
	inset int

	links    linkQueue
	pages    historyPages
	sess     *session.Session
	gen      int // increases with each session; stale events are dropped
	ticking  bool
	prompted bool
	// held are effects that need a session, made before the first one opened.
	held []state.Effect
	// opened says a session opened: from then on, /advisor with no session
	// waits for the next one, whose settings Deps.Advisor does not know.
	opened     bool
	startupErr error
	// watch follows the agent the view shows; watchGen drops its events
	// once it ends.
	watch    *session.AgentWatch
	watchGen int
	// kept is the draft a subagent's questions put aside (keepdraft.go).
	kept []keptDraft
	// viewIntent counts the view requests (opens and closes): only a watch
	// that opens for the latest shows (onAgentOpened). watchIntent is the
	// request the shown watch opened for, which its reopen keeps.
	viewIntent, watchIntent int
	// prompts appends to the history file in order (nil without one).
	prompts *history.Recorder
	// calls keeps the session calls in the order Update made them.
	calls  *calls
	search *searchWork
	// transcriptGen lets a delayed file preview skip a replaced transcript.
	transcriptGen *atomic.Int64
	// pointer is where the mouse is while a drag selects text, and
	// edgeTicking says the drag's edge scroll waits for its tick (mouse.go).
	pointer struct {
		x, y    int
		dragged bool   // motion or wheel movement since this press
		group   string // group header under the left press, until a drag or release
		run     bool   // the header under the press is a finished run's, not its first group's
	}
	edgeTicking bool
}

// Messages from goroutines and commands.
type (
	eventsMsg struct {
		gen     int
		events  []core.Event
		batches <-chan []core.Event
	}
	sessionClosedMsg struct{ gen int }
	openedMsg        struct {
		err     error
		sess    *session.Session
		history []session.LoadedRun
		older   *session.HistoryCursor
		stats   session.RunStats
	}
	withdrawnMsg struct{ text string }
	quitMsg      struct{}
	tickMsg      time.Time
)

// New returns the model; attach it to a program with Run.
func New(ctx context.Context, deps Deps) Model {
	if deps.Now == nil {
		deps.Now = time.Now
	}

	st := state.New(deps.Now())
	if deps.Picker {
		// The first keystrokes belong to the filter, even on a cold index.
		st.Mode = state.ModePicker
		st.Picker = state.Picker{Loading: true, All: deps.AllSessions || deps.Cwd == ""}
	}
	st.Details, st.Mouse, st.Title, st.Windows = deps.Details, deps.Mouse, deps.Title, deps.Windows
	st.NoToolGroups, st.NoPromptPin = deps.NoToolGroups, deps.NoPromptPin
	st.NoEditGroups, st.NoAdvisorGroups, st.NoAgentGroups = deps.NoEditGroups, deps.NoAdvisorGroups, deps.NoAgentGroups
	st.NoRunFolds = deps.NoRunFolds
	st.Home, _ = os.UserHomeDir()
	st.Host, _ = os.Hostname()
	st.FileLinks, st.NoSkillMentions = deps.FileLinks, deps.NoSkillMentions

	m := Model{
		ctx: ctx, deps: deps, st: st,
		cache: render.NewCache(render.Amber), theme: render.Amber, composer: newComposer(render.NewStyles(render.Amber)),
		drawnApproval: &shownApproval{},
		calls:         &calls{}, search: &searchWork{}, transcriptGen: &atomic.Int64{},
	}
	if deps.History != nil {
		m.prompts = history.NewRecorder(*deps.History)
	}

	return m
}

// onBackground picks the theme for the terminal's background.
func (m Model) onBackground(msg term.BackgroundColorMsg) Model {
	m.theme = render.ThemeFor(msg.Color)
	m.cache = render.NewCache(m.theme)
	m.composer.SetStyles(composerStyles(m.cache.Styles()))

	return m
}

// Run runs the TUI on the terminal and blocks until it exits.
func Run(ctx context.Context, deps Deps) (Exit, error) {
	final, err := term.Run(ctx, New(ctx, deps), deps.Terminal)
	fm, ok := final.(Model)
	if !ok {
		return Exit{}, err // the caller wraps it
	}
	fm.closeSide()
	if fm.sess != nil {
		_ = fm.sess.Close() // the program ended without /quit, for example on SIGTERM
	}

	if err == nil {
		err = fm.startupErr
	}

	return fm.Exit(), err // the caller wraps it
}

func (m Model) Init() term.Cmd {
	// The theme follows the terminal's background once it answers.
	if m.deps.Picker {
		return term.Batch(m.run(state.EffLoadPrompts{}), m.run(state.EffLoadSessions{}))
	}

	return term.Batch(m.run(state.EffLoadPrompts{}), m.open(m.deps.SessionID))
}

// onTerminalReport takes the terminal's answers to term's startup
// queries: its background color, and whether it tells shift+enter from
// enter, which picks the new-line hint (no answer at all, as from tmux:
// ctrl+j).
func (m Model) onTerminalReport(msg term.Msg) (term.Model, term.Cmd) {
	switch msg := msg.(type) {
	case term.BackgroundColorMsg:
		return m.onBackground(msg), nil
	case term.KeyboardEnhancementsMsg:
		return m.dispatch(state.KeyboardReported{Disambiguates: msg.SupportsKeyDisambiguation()})
	}

	return m, nil
}

func (m Model) Update(msg term.Msg) (term.Model, term.Cmd) {
	if cmd, handled := m.sideInput(msg); handled {
		return m, cmd
	}
	// File links only change styling. The next terminal frame paints
	// them without an extra pinned draw, draft comparison or clock check.
	if result, ok := msg.(linkResult); ok {
		return m.onLinksResolved(result)
	}
	edits := mayEditDraft(msg)
	var draft string
	if edits {
		draft = m.composer.Value()
	}
	next, cmd := m.update(msg)
	if nm, ok := next.(Model); ok {
		if m.side != nil && nm.side == m.side {
			nm.syncSide(m, msg)
		}
		if edits && nm.composer.Value() != draft { // a key, a paste, a recalled prompt, the editor
			nm.st, _ = state.Reduce(nm.st, state.TakeIn{})
		}
		if m.st.Find != nil && (nm.st.Find == nil || !nm.st.Find.Searching) {
			nm.search.stop()
		}
		if nm.transcriptGen != nil && nm.transcriptGen.Load() != nm.st.TranscriptGen {
			nm.transcriptGen.Store(nm.st.TranscriptGen)
			nm.cache.ForgetWindow()
		}
		nm.fitComposer()
		nm = nm.anchor()
		if links := nm.requestLinks(); links != nil {
			cmd = term.Batch(cmd, links)
		}
		if page := nm.requestHistory(); page != nil {
			cmd = term.Batch(cmd, page)
		}
		next = nm
	}

	return next, cmd
}

// mayEditDraft reports whether msg can change the composer's text, so
// Update compares the draft around it: not the session's events, the
// clock's ticks, a subagent view's events, or the mouse's motion and wheel,
// which come often while a run streams and edit nothing, as a large draft
// costs a copy for each comparison.
func mayEditDraft(msg term.Msg) bool {
	switch msg.(type) {
	case eventsMsg, tickMsg, *scrollStepMsg, agentEventsMsg, term.MouseMotionMsg, term.MouseWheelMsg, edgeMsg, term.WindowSizeMsg, term.GraphicsMsg, imageSentMsg:
		return false
	}

	return true
}

func (m Model) update(msg term.Msg) (term.Model, term.Cmd) {
	switch msg := msg.(type) {
	case term.WindowSizeMsg:
		return m.onSize(msg)
	case term.GraphicsMsg, imageSentMsg:
		return m.onGraphics(msg)
	case term.BackgroundColorMsg, term.KeyboardEnhancementsMsg:
		return m.onTerminalReport(msg)
	case term.MouseWheelMsg, term.MouseClickMsg, term.MouseMotionMsg, term.MouseReleaseMsg, edgeMsg:
		return m.onPointer(msg)
	case term.KeyPressMsg:
		return m.now().cancelLink().onKey(msg)
	case term.PasteMsg:
		return m.now().cancelLink().onPaste(msg)
	case eventsMsg:
		if msg.gen != m.gen {
			return m, next(msg.gen, msg.batches) // drain a closed session's last events
		}
		cmds := []term.Cmd{next(m.gen, msg.batches)}
		asked := m.pendingID()
		for _, e := range msg.events {
			var effects []state.Effect
			m.st, effects = state.Reduce(m.st, e)
			cmds = append(cmds, m.apply(effects)...) // such as reading the usage after a run
		}
		cmds = append(cmds, m.keepDraft(asked)...)
		cmds = append(cmds, m.restoreDraft()...)
		// The agent's questions change the composer's hint.
		m.composer.Placeholder = render.ShellPlaceholder(m.st)
		// After the events: a batch that starts a run starts the clock.
		cmds = append(cmds, m.afterChange())

		return m, term.Batch(cmds...)
	case sessionClosedMsg:
		if msg.gen == m.gen {
			m.sess = nil
		}

		return m, nil
	case openedMsg:
		return m.onOpened(msg)
	case olderMsg, *scrollStepMsg:
		return m.onHistory(msg)
	case agentOpenedMsg, agentEventsMsg, agentWatchEndedMsg:
		return m.onAgentMsg(msg)
	case withdrawnMsg, state.ImageAttached, state.ImageFailed:
		return m.onDraftResult(msg)
	case tickMsg:
		m = m.now()
		m.ticking = false

		return m, m.afterChange()
	case quitMsg:
		m.sess = nil

		return m, term.Quit
	case state.Failed, state.SessionsLoaded, state.ActivityLoaded, state.FilesLoaded, state.SkillsLoaded, state.MCPListed, state.ContextShown, state.AdvisorShown,
		state.ModelsLoaded, state.ConfigLoaded, state.ConfigSaved, state.DraftEdited, state.UsageLoaded, state.CacheLoaded, state.Copied,
		state.DiffShown, state.ReviewTargetsLoaded, state.PromptsLoaded, state.Found, state.ContinueFind:
		return m.dispatch(msg)
	case peekResult, state.PeekLoaded, state.FileOpened, state.LinkTimer:
		return m.onLinkResult(msg)
	}

	return m, nil
}

func (m Model) onOpened(msg openedMsg) (term.Model, term.Cmd) {
	if msg.err != nil {
		if m.opened {
			return m.dispatch(state.Failed{Err: msg.err})
		}
		// Setup can fail after the picker closes. Return the error to the
		// terminal before the user queues work for a session that never opened.
		m.startupErr = msg.err

		return m, term.Quit
	}
	m.gen++
	m.stopWatch()
	m.pages.reset(msg.older)
	m.sess, m.opened = msg.sess, true
	m.st.Priority = msg.sess.Priority()
	m.st.Yolo = msg.sess.Yolo()
	var cmds []term.Cmd
	// SessionOpened is still in the event stream. No lookup can use
	// the previous workspace in the meantime, even on a reopen.
	m.st.Settings.Workspace = ""
	if len(msg.history) > 0 || m.st.SessionID != "" {
		var effects []state.Effect
		m.st, effects = state.Reduce(m.st, state.HistoryLoaded{SessionID: msg.sess.ID(), Runs: msg.history, OlderRuns: msg.older.Len(), OlderStats: msg.stats})
		for _, e := range effects {
			switch e.(type) {
			case state.EffShowImage, state.EffDropImages:
				cmds = append(cmds, m.run(e))
			}
		}
	}
	batches := make(chan []core.Event)
	go batch(msg.sess.Events(), batches)
	cmds = append(cmds, next(m.gen, batches))
	for _, e := range m.held {
		cmds = append(cmds, m.run(e))
	}
	m.held = nil
	if !m.prompted && m.deps.Prompt != "" {
		m.prompted = true
		prompt := m.deps.Prompt
		m.deps.Prompt = ""
		updated, cmd := m.dispatch(state.Submit{Text: prompt})

		return updated, term.Batch(append(cmds, cmd)...)
	}

	return m, term.Batch(cmds...)
}

// dispatch reduces an intent and runs the effects it returns.
func (m Model) dispatch(intent any) (term.Model, term.Cmd) {
	var effects []state.Effect
	shell := m.st.Shell
	m.st, effects = state.Reduce(m.st, intent)
	m.syncShell(shell)
	cmds := append([]term.Cmd{m.afterChange()}, m.apply(effects)...)
	cmds = append(cmds, m.restoreDraft()...) // such as back in the view it was written in

	return m, term.Batch(cmds...)
}

// apply runs the effects: those on the composer and the agent view here,
// the rest as commands, held until a session opens when they need one.
func (m *Model) apply(effects []state.Effect) []term.Cmd {
	var cmds []term.Cmd
	for _, e := range effects {
		switch e := e.(type) {
		case state.EffSide:
			cmds = append(cmds, m.openSide(e.Question))
			continue
		case state.EffResolveLinks:
			cmds = append(cmds, m.queueLinks(e))

			continue
		case state.EffSetDraft:
			m.composer.SetValue(e.Text)
			m.composer.CursorEnd()

			continue
		case state.EffInsertText:
			m.composer.InsertString(e.Text)

			continue
		case state.EffCloseAgentView:
			m.stopWatch()
			m.viewIntent++ // a view still opening stays closed

			continue
		case state.EffCancelAgentView:
			// The view still opening stays closed; the one shown stays, and
			// its watch may still reopen.
			m.viewIntent++
			m.watchIntent = m.viewIntent

			continue
		case state.EffViewAgent, state.EffClear:
			m.viewIntent++ // a clear also calls off a view still opening
		}
		if a, ok := e.(state.EffAdvisor); ok && m.previewsAdvisor(a) {
			cmds = append(cmds, m.advisorBeforeSession(a))

			continue
		}
		if m.sess == nil && needsSession(e) {
			m.held = append(m.held, e) // sent once the session opens

			continue
		}
		cmds = append(cmds, m.run(e))
	}

	return cmds
}

// now sets the state's clock to deps.Now. The clock ticks only while
// something moves on screen, so a key sets it first: a first esc after the
// session sat idle is timed from the key, not from the last tick.
func (m Model) now() Model {
	m.st, _ = state.Reduce(m.st, state.Tick{Now: m.deps.Now()})

	return m
}

// afterChange keeps the clock ticking while anything moves on screen.
func (m *Model) afterChange() term.Cmd {
	moving := m.st.Busy || m.st.Live != nil || m.st.Status != "" || m.st.Toast != nil || m.st.AgentsRunning() || m.st.ShellRunning() || m.st.ReviewRunning()
	if v := m.st.View; v != nil {
		moving = moving || v.St.Busy || v.St.Live != nil // the viewed agent's spinner
	}
	if m.ticking || !moving {
		return nil
	}
	m.ticking = true

	return term.Tick(tickInterval, func(t time.Time) term.Msg { return tickMsg(t) })
}

// frame is what render.Screen draws around the state.
func (m Model) frame() render.Frame {
	return render.Frame{
		ApprovalPage: m.currentApprovalPage(),
		Width:        m.w, Height: m.h, Composer: m.composer.View(), ComposerHeight: m.composer.Height(), Draft: m.composer.Value(), Version: m.deps.Version,
	}
}

func (m Model) currentApprovalPage() int {
	if a, ok := m.st.PendingApproval(); ok && a.ID == m.approvalID {
		return m.approvalPage
	}
	return 0
}

type shownApproval struct {
	frame approvalFrame
	since time.Time
}

type approvalFrame struct {
	scope               approval.Answer
	id                  string
	page, width, height int
}

func (m Model) approvalFrame(a state.Approval) approvalFrame {
	return approvalFrame{id: a.ID, scope: a.Selected, page: m.currentApprovalPage(), width: m.w, height: m.h}
}

func (m Model) View() term.View {
	content, composerRow := render.Screen(m.st, m.cache, m.frame())
	v := term.NewView(content)
	if p := m.st.Peek; p != nil && p.Picture != nil && m.st.Mode != state.ModePicker && content != "" {
		x, y, w, h := render.PeekBounds(m.w, m.h, m.st.Peek)
		img := p.Picture
		v.Sixel = term.Sixel{X: x + (w-img.Cols)/2, Y: y + (h-img.Rows)/2, Cols: img.Cols, Rows: img.Rows, Seq: img.Seq}
	}
	if a, ok := m.st.PendingApproval(); ok {
		// View also measures layout (e.g. while scrolling). Only actual
		// terminal draws change which approval the user has seen.
		shown := m.drawnApproval
		frame := approvalFrame{}
		if m.st.Mode != state.ModePicker && m.st.Peek == nil && content != "" && m.cache.ApprovalFits(a, m.w, m.h) {
			frame = m.approvalFrame(a)
		}
		v.OnDraw = func() {
			if shown.frame != frame {
				*shown = shownApproval{frame: frame, since: time.Now()}
			}
		}
		v.OnDrawFailed = func() { *shown = shownApproval{} }
	}
	// With the mouse reported, which is the default, wheel events scroll
	// the transcript and a drag selects its text (mouse.go); the terminal's
	// own selection needs its modifier (Option in iTerm2 and Terminal,
	// Shift in most others). Without it, the terminal selects text and
	// turns the wheel into ↑ and ↓ (keys.go).
	v.Mouse = m.st.Mouse
	// term clears the title when the program ends.
	v.WindowTitle = m.st.WindowTitle()
	v.Status = programStatus(m.st.ProgramStatus())
	if m.side != nil {
		return m.sideView(v)
	}
	if c := m.composerCursor(); c != nil && composerRow >= 0 && m.st.Peek == nil {
		c.X += m.inset // inside the agent view's frame
		c.Y += composerRow
		v.Cursor = c
		m.searchCursor(c, composerRow)
	}

	return v
}

func trimmed(s string) string { return strings.TrimSpace(s) }

// previewsAdvisor reports whether Deps.Advisor answers /advisor now: no
// session opened yet, and the first is the one the TUI resolved at start,
// not one the picker chooses. /advisor ask is held as it is, for the
// session that opens to decide.
func (m *Model) previewsAdvisor(e state.EffAdvisor) bool {
	return m.sess == nil && !m.opened && !m.deps.Picker && m.deps.Advisor != nil && !e.Ask
}

// advisorBeforeSession answers /advisor while no session is open, from
// the configuration (Deps.Advisor), and holds an argument that changes
// the advisor until the session opens, where it applies quietly.
func (m *Model) advisorBeforeSession(e state.EffAdvisor) term.Cmd {
	shown := m.deps.Advisor(e.Arg)
	shown.Arg, shown.Pending = e.Arg, true
	if shown.OK && shown.Err == nil && strings.TrimSpace(e.Arg) != "" {
		m.held = append(m.held, state.EffAdvisor{Arg: e.Arg, Quiet: true})
	}

	return func() term.Msg { return shown }
}

// needsSession reports whether an effect talks to the open session.
func needsSession(e state.Effect) bool {
	switch e.(type) {
	case state.EffSubmit, state.EffSteer, state.EffSteerQueued, state.EffSetSettings, state.EffShell, state.EffAdvisor:
		return true
	}

	return false
}

// programStatus is the session's status records as the terminal layer
// sends them. A subagent's nickname is its ID when it is a valid one;
// another, which two nicknames could share, such as "Scout A" and
// "Scout-A", adds the start of the child's own ID's unique part, so each
// child keeps its ID whatever other children show, unless two such
// children's UUIDs start alike (one chance in about four billion).
func programStatus(records []state.ProgramStatus) []term.Status {
	out := make([]term.Status, len(records))
	used := make(map[string]bool, len(records))
	for i, r := range records {
		id := r.ID
		if id != "" {
			parts := strings.SplitN(id, "/", 2)
			if id = term.StatusID(parts...); id != r.ID || used[id] {
				id = apart(parts, r.Agent, i, used)
			}
			used[id] = true
		}
		out[i] = term.Status{ID: id, State: r.State, Kind: r.Kind, Title: r.Title, Msg: r.Msg}
	}

	return out
}

// apart is an ID for a nickname that is not a valid ID as it is, or that
// another child's took: its own ID's UUID, after "subagent-", first 8
// characters and then more, before the nickname made valid, or the
// record's index when even the whole ID is taken.
func apart(parts []string, agent string, index int, used map[string]bool) string {
	unique := strings.TrimPrefix(agent, "subagent-")
	nickname := parts[len(parts)-1]
	for n := 8; ; n += 8 {
		parts[len(parts)-1] = unique[:min(n, len(unique))] + "." + nickname
		if id := term.StatusID(parts...); !used[id] {
			return id
		}
		if n >= len(unique) {
			break
		}
	}
	parts[len(parts)-1] = strconv.Itoa(index) + "." + nickname

	return term.StatusID(parts...)
}
