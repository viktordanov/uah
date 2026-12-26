// Package session is the long-lived object the TUI and `uah exec` talk to. A
// session owns its settings, a queue of messages, and at most one live run,
// and it merges run events and its own events into one ordered stream.
package session

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/contextusage"
	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/goal"
	"github.com/viktordanov/uah/internal/hooks"
	"github.com/viktordanov/uah/internal/mcp"
	"github.com/viktordanov/uah/internal/sandbox"
	"github.com/viktordanov/uah/internal/toolpolicy"
	"github.com/viktordanov/uah/internal/usershell"
)

// ErrClosed means the session has been closed.
var ErrClosed = errors.New("session is closed")

const eventBuffer = 4096

// State is where the session is in its run lifecycle.
type State string

const (
	StateIdle     State = "idle"
	StateStarting State = "starting"
	StateRunning  State = "running"
	StateStopping State = "stopping"
	StateClosed   State = "closed"
)

// Options configure a new session.
type Options struct {
	// ID resumes that runner session; empty starts a new one.
	ID string
	// Resumed marks an ID that already has runs, for SessionOpened.
	Resumed  bool
	Settings Settings
	// Instructions, when set, is emitted after SessionOpened.
	Instructions *InstructionsLoaded
	// Hooks run at session events (nil runs none).
	Hooks *hooks.Runner
	// SessionsDir holds the runner session files; hooks get the file's path.
	SessionsDir string
	// Notices are shown after SessionOpened, such as configuration warnings.
	Notices []string
	// Infos are shown after the notices as information, not warnings.
	Infos []string
	// NewSettings are shown last, each as a LevelNewSetting notice: the
	// settings new since the user last ran uah.
	NewSettings []string
	// Source (including SourceReview) is recorded in a new session's sidecar
	// in SessionsDir when set.
	Source string
	// Interactive means a user answers approvals (ApprovalRequested and
	// Resolve). Otherwise commands that need approval are denied. An
	// interactive session also connects the engine's MCP servers as it
	// opens (MCPStarted). Live steers and clears return on acceptance
	// so a serial UI can still interrupt pending context preparation.
	Interactive bool
	// ComputerDir stores per-app grants shared by explicit --computer-use sessions.
	ComputerDir string
	// Parent is the spawning session of a subagent, recorded in the sidecar.
	Parent string
	// Review marks a /review's reviewer in its sidecar: the user's, not
	// one of the parent's agents, so the agent tools never reach it.
	Review bool
	// Ask, when set, answers this session's approvals instead of its own
	// prompts: a subagent asks through its parent.
	Ask approval.Ask
	// AskUser, when set, asks the user this session's agent's questions
	// (request_user_input) instead of its own events: a subagent asks
	// through its parent. A subagent's session without it offers no
	// questions, as no one reads its own events.
	AskUser engine.AskUser
	// Shell runs the commands the user types (RunShell); nil: none.
	Shell *usershell.Runner
	// Stream asks the engine for the model's text as it arrives
	// (engine.TextDelta), for a TUI or `uah exec --json`.
	Stream bool
	// FirstPrompt supplies the target for a new CLI review or the first
	// message from a resumed session whose sidecar predates this field.
	FirstPrompt string
	// Yolo allows yolo mode (--yolo): without it, SetSettings refuses the
	// mode.
	Yolo bool
	// Goals configures /goal ([goals]). A subagent's session (Parent set)
	// never has a goal.
	Goals goal.Settings
	// Tools is the tool policy the engine applies, recorded in the
	// sidecar when it restricts anything, so a resume keeps it.
	Tools toolpolicy.Policy
	// Grants are the directories the session made writable: a subagent
	// shares its parent's. Nil, the session makes its own, keeps them in
	// its sidecar, and gets back on resume the ones that still hold.
	Grants *sandbox.Grants
	// Persistent gives the models' persistent mode (persistent.go); nil,
	// no model has one, and effort persistent runs at high.
	Persistent PersistentModes
	// InheritsPersistent marks a fork of a parent whose history may hold
	// persistent mode's messages (engine.LiveSettings.PersistentHistory):
	// the copy may hold them, and its first run turns them off.
	InheritsPersistent bool
}

// Session is safe to use from any goroutine. All state lives on one internal
// goroutine, which is also the only writer of Events.
type Session struct {
	id  string
	eng engine.Engine
	// priority is Engine.Priority, read once when the session opens.
	priority bool
	// yolo is Options.Yolo.
	yolo bool
	in   chan any
	out  chan core.Event
	ctx  context.Context
	stop context.CancelFunc
	done chan struct{}
	// current is settings as the loop last set them, for the engine to
	// read from a run's goroutines (liveSettings).
	current atomic.Pointer[Settings]

	// Owned by the loop goroutine.
	settings Settings
	state    State
	queue    []core.UserInput
	sent     map[string]bool
	// live are messages sent into a running run, in order; the ones it had
	// not read when it ended go out again with the next run.
	live []core.UserInput
	// preparing holds the live steers and clears awaiting context.
	preparing liveInputs
	// startSteers are steers made while a run was starting.
	startSteers          []core.UserInput
	startClearAt         int // one plus the number of steers before the latest startup clear
	run                  engine.Run
	restartAfterStop     bool
	interruptWhenStarted bool
	closeReply           chan error
	// compactPending is a /compact the engine has not started yet.
	compactPending bool
	// compactFocus is what the pending /compact asked the summary to focus on.
	compactFocus string
	// clearPending is a /clear the engine has not confirmed yet.
	clearPending bool
	clearID      string // empty for an older sidecar
	// held are injected messages waiting for the next run (Inject).
	held []core.UserInput
	// wake are the held injected messages that should start a run
	// (wakeIdle), by ID, and quiet is set once the user stopped the last
	// run, which leaves them for the user's next message.
	wake  map[string]bool
	quiet bool
	// injected are the injected messages sent into the live run that the
	// runner has not recorded yet: a run that ends first holds them again.
	injected []core.UserInput
	// startHeld are the held messages a starting run took, held again if
	// it fails to start.
	startHeld   []core.UserInput
	hooks       hookState
	interactive bool
	// policy is Options.Tools: a call it does not allow was refused before
	// it ran, so no PostToolUse hook sees it.
	policy toolpolicy.Policy
	// stream is Options.Stream, for each run.
	stream bool
	// approvals are the pending approvals' reply channels by ID.
	approvals    map[string]pending
	computerDir  string
	computerApps map[string]string // bundle ID to the decision approved this session
	// questions are the pending questions by ID.
	questions map[string]openQuestions
	// askOverride is Options.Ask, askUserOverride Options.AskUser.
	askOverride     approval.Ask
	askUserOverride engine.AskUser
	// subagent includes children resumed directly by ID.
	subagent bool
	// sessionsDir holds the sidecar the settings are saved in ("": none).
	sessionsDir  string
	cacheLease   GoCacheLease
	createdLease fs.FileInfo
	shutdown     func() error
	// shell runs the user's commands; shells stops each running one by ID.
	shell  *usershell.Runner
	shells map[string]context.CancelFunc
	// clearedShells are the running ones from before a clear.
	clearedShells map[string]bool
	// reviewStop stops the running /review (Review), nil when none runs.
	reviewStop context.CancelFunc
	// reviewerID is the running /review's reviewer, an agent of the main
	// agent's.
	reviewerID string
	// firstPromptPending is a new session whose sidecar has no first
	// message yet; the first run records it.
	firstPromptPending bool
	// afterTool marks the queued SendAfterTool messages; modelBusy, a model request under way.
	afterTool       map[string]bool
	modelBusy       bool
	savedQueue      []string // what the sidecar keeps as Queued
	savedQueueBytes []int    // matching original submission lengths
	savedOrigins    []string // matching user stamps
	savedClear      bool     // last clear_pending written with the queue
	savedClearID    string
	savedHeld       []string // what the sidecar keeps as Held
	savedHeldIDs    []string // matching notification IDs in HeldIDs
	// goal is the session's goal and its accounting (goal.go).
	goal goalState
	// grants are the directories the session made writable (grants.go);
	// ownGrants, its own and kept in its sidecar, not a parent's.
	grants    *sandbox.Grants
	ownGrants bool
	// persistent is the session's persistent mode (persistent.go), and
	// persistentHistory, for any goroutine, whether the history may hold
	// its messages (persistentState.held).
	persistent        persistentState
	persistentHistory atomic.Bool
	// runLive are the live run's settings: what it started with and the
	// live changes it took (setLive).
	runLive Settings
}

// On direct resume, a child with a plain UUID may have its parent or
// subagent source only in the saved sidecar.
func childSession(id, parent, source, savedSource string) bool {
	return parent != "" || source == SourceSubagent || savedSource == SourceSubagent || strings.HasPrefix(id, SubagentIDPrefix)
}

// Open starts a session. Its first event is SessionOpened.
func Open(ctx context.Context, eng engine.Engine, opts Options) (*Session, error) {
	if err := opts.Settings.Validate(); err != nil {
		return nil, fmt.Errorf("failed to open session: %w", err)
	}
	if opts.Settings.Mode.AsksNoOne() && !opts.Yolo {
		return nil, errors.New("failed to open session: yolo mode needs --yolo")
	}
	id := opts.ID
	if id == "" {
		id = uuid.NewString()
	}
	// The kept queue is read first: Open reports it before it returns, so
	// Events must hold all of it, however long.
	var sc Sidecar
	var scErr error
	if opts.SessionsDir != "" {
		sc, _, scErr = ReadSidecar(opts.SessionsDir, id)
	}
	parent := cmp.Or(opts.Parent, sc.Parent)
	use, err := beginCacheUse(opts.SessionsDir, id, parent)
	if err != nil {
		return nil, fmt.Errorf("failed to open session: %w", err)
	}
	runCtx, stop := context.WithCancel(ctx)
	s := &Session{
		id: id, eng: eng, priority: eng.Priority(), yolo: opts.Yolo,
		computerDir: opts.ComputerDir,
		in:          make(chan any, eventBuffer), out: make(chan core.Event, eventBuffer+queuedRoom(sc)+heldRoom(sc)+len(sc.Grants)+len(opts.Notices)+1+len(opts.Infos)+len(opts.NewSettings)),
		ctx: runCtx, stop: stop, done: make(chan struct{}),
		settings: opts.Settings, state: StateIdle, sent: map[string]bool{}, afterTool: map[string]bool{},
		hooks:       hookState{runner: opts.Hooks, resumed: opts.Resumed, tools: map[string]core.ToolCalled{}},
		interactive: opts.Interactive, stream: opts.Stream, approvals: map[string]pending{}, questions: map[string]openQuestions{}, askOverride: opts.Ask, policy: opts.Tools,
		askUserOverride: opts.AskUser,
		subagent:        childSession(id, parent, opts.Source, sc.Source),
		sessionsDir:     opts.SessionsDir, cacheLease: use.managed(id), shell: opts.Shell, shells: map[string]context.CancelFunc{}, clearedShells: map[string]bool{},
		// A resumed session that never ran has no first message yet.
		firstPromptPending: !opts.Resumed || opts.FirstPrompt == "",
	}
	s.createdLease = use.newChildLease(id, &opts)
	// Every caller must wait for the same engine shutdown. Forget can
	// remove a group from the map before it finishes stopping its shells.
	s.shutdown = sync.OnceValue(func() error {
		defer use.close()

		return s.closeResources()
	})
	settled, persistentNote := s.settlePersistent(opts.Settings, opts.Persistent)
	opts.Settings, s.settings = settled, settled
	s.openPersistent(opts.Persistent, sc, opts.InheritsPersistent)
	s.current.Store(&opts.Settings)
	s.out <- SessionOpened{At: time.Now(), ID: id, Resumed: opts.Resumed, Engine: eng.Name(), Settings: opts.Settings, Name: sc.Name}
	if persistentNote != "" {
		opts.Notices = append(opts.Notices, persistentNote)
	}
	if opts.Instructions != nil {
		loaded := *opts.Instructions
		loaded.At = time.Now()
		s.out <- loaded
	}
	if opts.SessionsDir != "" {
		s.hooks.transcriptPath = filepath.Join(opts.SessionsDir, id+".session.jsonl")
		if opts.Source != "" && !opts.Resumed {
			if err := writeSidecar(opts.SessionsDir, id, Sidecar{Source: opts.Source, Created: time.Now().UTC(), Parent: opts.Parent, Review: opts.Review}); err != nil {
				s.out <- Notice{At: time.Now(), Level: LevelWarning, Message: err.Error()}
			}
		}
		s.saveSettings(opts.Settings)
		s.saveTools(opts.Tools)
		s.noteOpened(opts.FirstPrompt)
		s.restoreQueue(sc, scErr)
		s.restoreHeld(sc)
	}
	s.openGrants(opts.Grants, opts.Settings.Workspace, sc)
	s.openGoal(opts.Goals, opts.Parent == "" && opts.Source != SourceSubagent)
	for _, n := range opts.Notices {
		s.out <- Notice{At: time.Now(), Level: LevelWarning, Message: n}
	}
	for _, n := range opts.Infos {
		s.out <- Notice{At: time.Now(), Level: LevelInfo, Message: n}
	}
	for _, n := range opts.NewSettings {
		s.out <- Notice{At: time.Now(), Level: LevelNewSetting, Message: n}
	}
	s.startHooks(opts.Resumed)
	if opts.Interactive {
		s.startMCP()
	}
	go s.loop()

	return s, nil
}

// ID is the runner session ID; resume the session with it.
func (s *Session) ID() string { return s.id }

// Priority reports whether the session's provider accepts priority
// processing, so /fast can turn it on (engine.Engine.Priority).
func (s *Session) Priority() bool { return s.priority }

// Yolo reports whether the session may run in yolo mode: it started with
// --yolo.
func (s *Session) Yolo() bool { return s.yolo }

// Events is the ordered stream of run and session events. It is closed after Close.
func (s *Session) Events() <-chan core.Event { return s.out }

// Submit sends a message: it starts a run when idle and queues it while a run
// is live. Queued messages go out together when the run ends.
func (s *Session) Submit(text string) (core.UserInput, error) {
	return s.Send(text, SendAfterRun)
}

// SteerNow sends a message to the agent now. With live input it reaches the
// running agent, which drops the model response under way for it; otherwise
// the run is interrupted and a new run starts with the queue and this message.
func (s *Session) SteerNow(text string) (core.UserInput, error) {
	return s.Send(text, SendNow)
}

// When is when a message sent while a run is live reaches the agent: now
// (SteerNow), after the next tool call (sendAfterTool), or after the run.
type When int

const (
	SendNow When = iota
	SendAfterTool
	SendAfterRun
)

// SteerQueued sends every queued message now, in order, as SteerNow sends
// one (ctrl+enter on an empty composer). It reports how many there were.
func (s *Session) SteerQueued() (int, error) {
	return call[int](s, cmdSteerQueued{})
}

// Interrupt stops the live run gracefully. Queued messages stay queued.
func (s *Session) Interrupt() error {
	_, err := call[struct{}](s, cmdInterrupt{})

	return err
}

// Withdraw takes a queued message back before it is sent. It reports whether
// the message was still queued.
func (s *Session) Withdraw(id string) (bool, error) {
	return call[bool](s, cmdWithdraw{id: id})
}

// SetSettings changes the settings and reports when they apply.
func (s *Session) SetSettings(settings Settings) (Applied, error) {
	if err := settings.Validate(); err != nil {
		return "", err
	}
	if settings.Mode.AsksNoOne() && !s.yolo {
		return "", errors.New("yolo mode needs --yolo when the session starts")
	}

	return call[Applied](s, cmdSettings{settings: settings})
}

// MCPServers reports the engine's MCP servers; ok is false when the engine
// does not run MCP servers.
func (s *Session) MCPServers() (servers []mcp.ServerStatus, ok bool) {
	l, ok := s.eng.(engine.MCPLister)
	if !ok {
		return nil, false
	}

	return l.MCPServers(), true
}

// Skills lists the skills a run in the session's workspace may load, for
// the TUI's "$" menu; none when the engine cannot list them.
func (s *Session) Skills() []engine.Skill {
	l, ok := s.eng.(engine.SkillLister)
	if !ok {
		return nil
	}

	return l.Skills(s.current.Load().Workspace)
}

// MCP is the engine's MCP servers, for their prompts and resources; nil
// when the engine runs none.
func (s *Session) MCP() *mcp.Manager {
	if c, ok := s.eng.(engine.MCPClient); ok {
		return c.MCP()
	}

	return nil
}

// ContextUsage breaks down the context of the last model request; ok is
// false when the engine cannot or no request was sent yet.
func (s *Session) ContextUsage() (contextusage.Usage, bool) {
	r, ok := s.eng.(engine.ContextReporter)
	if !ok {
		return contextusage.Usage{}, false
	}

	return r.ContextUsage(s.id)
}

// Advisor applies /advisor's argument and says what the session's advisor
// is then (engine.Advisor); ok is false when the engine has none.
func (s *Session) Advisor(arg string) (status string, ok bool, err error) {
	a, ok := s.eng.(engine.Advisor)
	if !ok {
		return "", false, nil
	}
	status, err = a.Advisor(s.id, s.current.Load().Provider, arg)

	return status, true, err
}

// AdvisorState is the session's advisor as /advisor's guide and /advisor
// ask need it (engine.Advisor); ok is false when the engine has none.
func (s *Session) AdvisorState() (engine.AdvisorState, bool) {
	a, ok := s.eng.(engine.Advisor)
	if !ok {
		return engine.AdvisorState{}, false
	}

	return a.AdvisorState(s.id, s.current.Load().Provider), true
}

// Close interrupts a live run, waits for it to end, and closes Events. It
// then closes the engine when it holds resources between runs, such as MCP
// servers. Concurrent and later calls wait for the same result.
func (s *Session) Close() error {
	return s.shutdown()
}

func (s *Session) closeResources() error {
	err := s.close()
	s.preparing.workers.Wait()
	if f, ok := s.eng.(engine.Forgetter); ok {
		f.Forget(s.id)
	}
	if c, ok := s.eng.(io.Closer); ok {
		if cerr := c.Close(); cerr != nil && err == nil {
			err = fmt.Errorf("failed to close the engine: %w", cerr)
		}
	}

	return err
}

func (s *Session) close() error {
	reply := make(chan error, 1)
	select {
	case s.in <- cmdClose{reply: reply}:
	case <-s.done:
		return nil
	}
	select {
	case err := <-reply:
		<-s.done

		return err
	case <-s.done:
		return nil
	}
}

// Send sends a message: it starts a run when idle, and while a run is live
// it reaches the agent when says.
func (s *Session) Send(text string, when When) (core.UserInput, error) {
	return s.SendWithContext(text, len(text), when)
}

// SendWithContext preserves the length of the original request when a
// child note follows it. A zero length identifies a hook continuation.
// Like Send and Submit, it sends a message no person wrote here, such as a
// subagent's task or an MCP prompt: it carries no user stamp (SendUser).
func (s *Session) SendWithContext(text string, userBytes int, when When) (core.UserInput, error) {
	return s.send(cmdSubmit{text: text, when: when, userBytes: userBytes, authored: -1})
}

// SendUser sends a message a person wrote: the user typed or steered it, in
// the TUI, to a child, or as `uah run`'s prompt. Its first authored bytes
// are theirs (the rest, such as the MCP resources its mentions attached,
// are not), and the message carries the user's stamp (OriginUser), the only
// user input the auto-reviewer trusts.
func (s *Session) SendUser(text string, authored int, when When) (core.UserInput, error) {
	return s.send(cmdSubmit{text: text, when: when, userBytes: len(text), authored: min(max(authored, 0), len(text))})
}

func (s *Session) send(c cmdSubmit) (core.UserInput, error) {
	if strings.TrimSpace(c.text) == "" {
		return core.UserInput{}, errors.New("the message is empty")
	}

	return call[core.UserInput](s, c)
}
