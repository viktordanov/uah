// Package engine is the seam between a session and how it runs uah-core,
// uah's runtime: the embedded engine runs uah-core's packages in process, so
// messages and settings reach a live run.
package engine

import (
	"context"
	"io/fs"

	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/contextusage"
	"github.com/viktordanov/uah/internal/mcp"
	"github.com/viktordanov/uah/internal/sandbox"
)

// DefaultMaxAttempts is how many times a model request is sent before
// the run fails, unless the request sets its own: the first attempt and
// nine retries, which the runner's client spaces 2 s apart, doubling to
// at most 30 s (about 3 minutes in all). The runner's own default is 5.
const DefaultMaxAttempts = 10

// Engine starts runs.
type Engine interface {
	Name() string
	// Priority reports whether the session's provider accepts priority
	// processing (service_tier "priority", /fast). It is the one thing
	// that varies: by provider, not by engine.
	Priority() bool
	// Start begins a run. The sink receives RunStarted first and RunFinished
	// last once Start succeeds, from one goroutine at a time.
	Start(ctx context.Context, req core.Request, opts Options, sink core.Sink) (Run, error)
}

// MCPLister is an engine that runs MCP servers (the embedded engine). An
// engine that also holds them between runs implements io.Closer, and the
// session closes it.
type MCPLister interface {
	// MCPServers reports each configured server, starting them if needed.
	MCPServers() []mcp.ServerStatus
}

// MCPClient is an engine whose MCP servers the user reaches directly:
// their prompts as slash commands and their resources after "@".
type MCPClient interface {
	// MCP is the engine's servers; nil when none are configured.
	MCP() *mcp.Manager
}

// MCPStarter is an engine whose MCP servers can connect before its first
// run, so an interactive session connects them when it opens.
type MCPStarter interface {
	// StartMCP connects the configured servers, once per engine, waits
	// until each has started or failed, and reports them; nil when there
	// are none, or ctx ended or the engine closed first.
	StartMCP(ctx context.Context) []mcp.ServerStatus
}

// SkillLister is an engine that can list the skills a run in a workspace
// may load, for the TUI's "$" menu.
type SkillLister interface {
	// Skills lists them, a name found in a more specific root first; none
	// with skills off or a tool policy that refuses SkillUse.
	Skills(workspace string) []Skill
}

// Skill is a skill for the "$" menu: its name, which a mention uses, the
// name to show, and what it is for.
type Skill struct{ Name, DisplayName, Description string }

// ContextReporter is an engine that can break down the context of its last
// model request, for /context.
type ContextReporter interface {
	ContextUsage(sessionID string) (contextusage.Usage, bool)
}

// Rewinder is an engine that can cut a session's context at an earlier
// message, as Codex's backtrack.
type Rewinder interface {
	// Rewind makes the session's next model request end just before the
	// message messageID, and records the cut next to the session, which
	// keeps every item. The session must be idle. held are the inputs that
	// went to the agent in the same batch before the message (a subagent's
	// notification, a shell command's record, an earlier queued message):
	// the cut drops them too, so they go again with the next message.
	Rewind(ctx context.Context, sessionID, messageID string) (ev Rewound, held []core.UserInput, err error)
}

// Options are run settings that core.Request does not carry.
type Options struct {
	// Started closes once the session has forwarded inputs and reserved
	// any clear accepted during Start. Direct callers leave it nil.
	Started <-chan struct{}
	// CacheLease reports the session's open cache lease. Nil disables
	// managed caches. The engine cannot close or replace the lease.
	CacheLease func() (fs.FileInfo, error)
	// Subagent includes resumed children whose IDs predate the child prefix.
	Subagent bool
	// ServiceTier is empty for standard, priority, or ultrafast.
	ServiceTier string
	// AdaptiveEffort is "1-step" or "2-steps": a follow-up request after
	// tool results goes that many effort levels below the session's, and a
	// new main session starts with the workspace's context ("" or "off":
	// neither).
	AdaptiveEffort string
	// Mode is the permission mode: the sandbox commands run in and who
	// decides what needs approval ("": the engine's configured sandbox).
	Mode approval.Mode
	// Compact compacts the context before the run's first model request.
	// CompactFocus is what the summary should focus on, as
	// /compact <instructions>.
	Compact      bool
	CompactFocus string
	// Clear drops the context before the run's first model request, as
	// /clear does.
	Clear bool
	// ClearID links a pending clear to its journaled baseline. ClearApplied
	// acknowledges an already committed clear after a crash.
	ClearID      string
	ClearApplied func(id string)
	// Ask asks the user to approve a command; nil means no one can, as in
	// a headless run.
	Ask approval.Ask
	// DesktopDispatched reports the operation and effective arguments
	// after any PreToolUse rewrite, once the job reaches the plugin.
	DesktopDispatched func(id, arguments string)
	// ScriptedDesktopFinished reports effective arguments only after dispatch.
	// Keep them separate from the abbreviated bridge transcript.
	ScriptedDesktopFinished func(core.ToolFinished, string)
	// AskAnytime asks the user like Ask, also after the run ends, for work
	// that outlives the run, such as a subagent's approvals. Such a prompt
	// stays open until it is answered, its context ends, or the session
	// closes (nil: no one can).
	AskAnytime approval.Ask
	// AskUser asks the user the agent's questions (request_user_input) and
	// waits for the answers; nil means no one can, as in a headless run.
	AskUser AskUser
	// AskUserAnytime asks like AskUser, also after the run ends: a
	// subagent's questions, as AskAnytime asks its approvals (nil: no one
	// can).
	AskUserAnytime AskUser
	// Notify adds an engine event to the session's stream, also after the
	// run ends, such as a subagent's progress (nil: the run's stream).
	Notify func(core.Event)
	// Inject gives the agent a message without a turn of its own: into the
	// live run, else with the next message (Session.Inject). A subagent's
	// notification to its parent goes this way (nil: dropped); live says
	// it went into the live run, and withdraw takes a held one back unsent.
	Inject func(text string) (withdraw func(), live bool)
	// Stream reports the model's text as it arrives, for the run's own
	// turn requests.
	Stream bool
	// Goal answers the goal tools (get_goal, create_goal, update_goal)
	// with the session's goal: the result for the model, or an error the
	// model reads (nil: the session has no goals, as a subagent's).
	Goal GoalTool
	// Continue is asked, when the run is about to end, for a message that
	// keeps it going instead, such as the goal's next continuation (nil, or
	// a nil message: the run ends).
	Continue func(ctx context.Context) *Continuation
	// Settings are the session's settings now, with the changes made while
	// the run is live, all from one change (nil: the run's, as it started).
	// Subagents inherit these model settings and the run's applied mode.
	Settings func() LiveSettings
	// Grants are the directories the session made writable: writable
	// roots for patches and sandboxed commands, from the next command
	// after each is added. The run adds a worktree of the workspace's
	// repository that a patch or an escalated command writes to, and a
	// directory the user allows in an approval (nil: none, and none added).
	Grants *sandbox.Grants
}

// Continuation proposes an input for the same run. After reading any
// instructions and before delivering it, call Accept once. A newer
// submission or changed goal can retire it while those reads are in flight.
type Continuation struct {
	Input  core.UserInput
	Accept func() bool
}

// LiveSettings are the settings a session can change while a run is live.
type LiveSettings struct {
	Model, Effort, ServiceTier, AdaptiveEffort string
	Mode                                       approval.Mode
	// PersistentHistory says the session's history may hold persistent
	// mode's messages, which a fork copies and turns off.
	PersistentHistory bool
}

// GoalTool runs one goal tool call against the session's goal.
type GoalTool func(ctx context.Context, name, arguments string) (string, error)

// GoalPlanType is the remote job plan a goal tool call runs as: the
// session has already applied the call, and the job completes at once
// with its result.
const GoalPlanType = "uah.goal"

// GoalPlan is the plan of a goal call's job: the tool and the result the
// session returned.
type GoalPlan struct {
	Tool   string `json:"tool"`
	Result string `json:"result"`
}

// Forgetter is an engine that keeps per-session state across runs; the
// session calls Forget when it closes, so the state does not outlive it.
type Forgetter interface {
	Forget(sessionID string)
}

// AfterToolRun orders queued messages against the next provider request,
// whether or not a steer requires context preparation.
type AfterToolRun interface {
	// TurnReady acknowledges the ordered TurnStarted event after the
	// session has reserved any inputs released by translation.
	TurnReady(id string)
	// ReserveAfterTool holds the next provider call for all inputs in
	// the batch. Use fresh IDs and send in order, ending with a user
	// message. False leaves the batch queued if invalid or already busy.
	ReserveAfterTool(batch []core.UserInput) bool
}

// LivePreparer is an optional run capability for steers and clears
// requiring filesystem or subprocess work. PrepareLive runs off the
// session loop. Its returned function submits the prepared batch in
// order on the loop, unless the run stopped first. A nil input is Clear,
// with the session's request ID. A steer has an empty clearID.
type LivePreparer interface {
	AfterToolRun
	// ReserveClear holds the next model request until the corresponding
	// prepared baseline arrives. Called synchronously before a nil input.
	ReserveClear()
	// WithdrawAfterTool releases only an unsent input's reservation.
	WithdrawAfterTool(id string)
	PrepareLive(ctx context.Context, input *core.UserInput, clearID string) (deliver func() error)
}

// Run is a started run. A method that changes the live run returns an
// error when the run can no longer take the change, such as after it
// stopped; the session then applies it from the next run.
type Run interface {
	// Send delivers a message to the live run.
	Send(input core.UserInput) error
	// SetEffort changes the effort for the next model request.
	SetEffort(effort string) error
	// SetModel changes the model for the next model request.
	SetModel(model string) error
	// SetServiceTier changes the tier for the next model request (an
	// error when the provider has no priority tier).
	SetServiceTier(tier string) error
	// SetAdaptiveEffort changes adaptive effort ("off", "1-step", or
	// "2-steps") from the next model request.
	SetAdaptiveEffort(value string) error
	// SetMode changes the permission mode from the next command and the
	// next model request.
	SetMode(mode approval.Mode) error
	// Compact compacts the context before the next model request, with
	// the summary focused on focus when it is not empty.
	Compact(focus string) error
	// Clear drops the context before the next model request: the model
	// starts fresh in the same session. Echo the request ID on success
	// so an older job cannot acknowledge a newer clear.
	Clear(id string) error
	// Interrupt stops the run gracefully.
	Interrupt()
	// Kill stops the run at once.
	Kill()
	// Wait blocks until the run ends.
	Wait() (core.Result, error)
}
