package state

import (
	"strings"
	"time"

	"github.com/viktordanov/uah/internal/cmdparse"
	"github.com/viktordanov/uah/internal/contextusage"
	"github.com/viktordanov/uah/internal/engine"

	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/gitdiff"
	"github.com/viktordanov/uah/internal/mcp"
	"github.com/viktordanov/uah/internal/patch"
)

// Kind is what a transcript item shows.
type Kind int

const (
	KindUser Kind = iota
	KindRun
	KindTurn
	KindTool
	KindAssistant
	KindReasoning
	KindNotice
	// KindAgent is a subagent: Name is its nickname, Label its role, Text
	// its ID, Detail its state, Started when its current work began, and
	// Sub its latest tool calls (KindTool items) for the detailed view.
	KindAgent
	// KindContext is a /context breakdown in Context.
	KindContext
	// KindFinish ends a run: its Status, Started, and Wall.
	KindFinish
	// KindMCP is the /mcp panel: MCP holds the servers, and Final asks for
	// the verbose form.
	KindMCP
	// KindShell is a command the user ran in shell mode (shell.go): Text
	// is the command, Detail its output, Tool its state, Exit its exit
	// code, Label why it was refused, and Input whether the agent has it.
	KindShell
	// KindDiff is /diff's changes in GitDiff (review.go).
	KindDiff
	// KindReview is a /review in Review: running, then its findings
	// (review.go).
	KindReview
	// KindHistoryPage stands in for a saved page outside the window.
	// Its rows stay on disk until the shell requests that page again.
	KindHistoryPage
)

// InputState tracks a user message from the queue to the runner.
type InputState string

const (
	InputQueued    InputState = "queued"
	InputSent      InputState = "sent"
	InputDelivered InputState = "delivered"
	InputFailed    InputState = "failed"
	InputCleared   InputState = "cleared" // a command's record the agent never gets
)

// ToolState tracks one tool call.
type ToolState string

const (
	ToolCalled  ToolState = "called"
	ToolRunning ToolState = "running"
	ToolOK      ToolState = "ok"
	ToolFailed  ToolState = "failed"
	ToolStopped ToolState = "stopped" // still running when its run ended
)

// Item is one transcript entry. Fields apply by Kind. Version grows on every
// change, so renderers can cache by (Key, Version).
type Item struct {
	Kind    Kind
	Key     string
	Version int
	redraws int // presentation-only increments of Version

	// KindUser, KindAssistant, KindReasoning, KindNotice
	Text string
	// Raw is a KindUser message as sent, with its image tags.
	Raw   string
	Input InputState
	Final bool
	Level string // KindNotice: "info", "warning", "error"
	// Routine is a KindNotice about the agent's work that needs nothing
	// from the user, such as a decision on a call, a background shell's
	// end or a compaction: it joins the group of calls before it and shows
	// only when that group is open (toolgroups.go).
	Routine bool
	// Streaming means the model is still writing a KindAssistant or
	// KindReasoning item (stream.go).
	Streaming  bool
	contextCut bool // an applied /clear, including one in a replayed page
	taskRule   bool // a tagged directory update or instruction check that rewinds with the prompt
	// Links are the words of a KindAssistant message that name files in
	// the workspace (links.go), and linked the text they were looked up in.
	Links  map[string]FileLink
	linked string

	// KindRun
	RunID  string
	Status core.Status
	Wall   time.Duration
	Tokens int64

	// KindTurn
	Turn     int
	In, Out  int64
	Pending  bool
	Started  time.Time
	Duration time.Duration

	// KindMCP
	MCP []mcp.ServerStatus

	// KindTool
	Name   string
	Label  string
	Tool   ToolState
	Detail string
	// Diff is what an applied apply_patch call changed (engine.PatchApplied).
	Diff []patch.FileDiff
	// Command is a Bash call's command, whole, as the model sent it.
	Command string
	// Verb and Parts are the call's compact line, shaped once when it
	// arrives (toolcalls.go): Verb its label (READ, LIST, SEARCH, ASK; ""
	// for the tool's own) and Parts its text in styled runs (nil: Label).
	Verb  string
	Parts []cmdparse.Part
	// ErrorLine says why the call failed; Result sums up an MCP call's
	// result, or is the advisor's advice; Note is the auto-reviewer's
	// approval of it (toolcalls.go).
	ErrorLine, Result, Note string
	// Answers are what the user answered to a request_user_input call, a
	// line per question (questions.go).
	Answers []string
	// Group are the names on a call's compact line when calls after it
	// joined it (skills loaded one after another); MergedInto is the key
	// of the call whose line shows this one.
	Group      []string
	MergedInto string
	group      *ToolGroup // compact calls, an edit or a notice sequence
	notice     *noticePart
	fold       *RunFold // a finished run's work under one row (runfolds.go)
	decision   decision // which way a routine decision went, which its group counts
	run        string   // "run:<ID>" of the run that put the item last, which alone can fold it; "" outside runs
	refolds    int      // fold changes, which change the item's height (HeightVersion)

	// KindContext
	Context *contextusage.Usage

	// KindShell
	Exit       int
	ShellBytes int // output received, including text that rolled out of Detail

	// KindAgent
	Sub []Item
	// Agent is the latest update of a KindAgent: its spawn call's ID and
	// message, model, effort, and why it failed.
	Agent *engine.AgentUpdated

	// KindDiff
	GitDiff *gitdiff.Diff
	// KindReview
	Review *Review
}

// put appends an item, or replaces the item with the same key.
func (s *State) put(it Item) {
	if s.Live != nil {
		it.run = "run:" + s.Live.RunID // an imported prior run has no ID, and is a run all the same
	}
	s.countRunningShell(&it, 1)
	if i, ok := s.index.at(it.Key); ok {
		s.countRunningShell(&s.Items[i], -1)
		it.Version, it.redraws, it.fold, it.refolds = s.Items[i].Version, s.Items[i].redraws, s.Items[i].fold, s.Items[i].refolds
		prior := s.Items[i].group
		s.Items[i] = it
		s.syncGroup(i, prior, marks{})
		if f := s.Items[i].fold; f != nil && s.Items[i].run != "" && s.Items[i].run != "run:"+f.RunID {
			s.refold(f.RunID, true) // another run's call now: out of the fold at once
		} else {
			s.refoldItem(&s.Items[i])
		}
		s.edited(i)
		s.noteLinks(&s.Items[i])
		s.noteImages(&s.Items[i], false)

		return
	}
	s.index.appendItem(&it, len(s.Items))
	s.Items = s.itemHead.push(s.Items, it)
	s.syncGroup(len(s.Items)-1, nil, marks{})
	s.noteRewindRow(&it)
	s.noteLinks(&s.Items[len(s.Items)-1])
	s.noteImages(&s.Items[len(s.Items)-1], true)
}

// update changes the item with key in place and reports whether it exists.
func (s *State) update(key string, fn func(*Item)) bool {
	i, ok := s.index.at(key)
	if !ok {
		if agent, exists := s.archive.agents[key]; exists {
			fn(agent)
			agent.Version++

			return true
		}

		return false
	}
	s.countRunningShell(&s.Items[i], -1)
	prior, before := s.Items[i].group, s.Items[i].marks()
	fn(&s.Items[i])
	s.syncGroup(i, prior, before)
	s.refoldItem(&s.Items[i])
	s.countRunningShell(&s.Items[i], 1)
	s.edited(i)
	s.noteLinks(&s.Items[i])
	s.noteImages(&s.Items[i], false)

	return true
}

// DisplayCommand removes terminal controls from the full command without
// changing the original arguments or flattening scripts.
func (it *Item) DisplayCommand() string { return displayText(it.Command) }

// PromptLine returns just the first line of the prompt, safe for the
// pinned row. Image tags have already been replaced in Text.
func (it *Item) PromptLine() string {
	line, _, _ := strings.Cut(strings.TrimSpace(it.Text), "\n")
	return displayText(line)
}

// TranscriptVisible reports whether this mode shows the item. Rewinds,
// height estimates and activity tracking must agree without drawing it.
func (s *State) TranscriptVisible(it *Item) bool {
	if f := s.RunFold(it); f != nil && (it.Key == f.First || !f.Expanded) {
		return it.Key == f.First // the header shows, even on a turn or reasoning
	}
	switch it.Kind {
	case KindHistoryPage:
		return false
	case KindRun, KindTurn:
		return s.Details
	case KindFinish:
		return !s.Details
	case KindContext:
		return it.Context != nil && it.Context.Window > 0
	case KindReview:
		return it.Review != nil
	case KindReasoning:
		return s.ShowReasoning
	case KindNotice:
		return s.noticeVisible(it)
	case KindTool:
		if g := s.ToolGroup(it); g != nil {
			return g.Expanded || g.First == it.Key
		}
		return s.Details || it.MergedInto == "" || len(it.Diff) > 0
	case KindAgent:
		return s.Details || it.Detail != engine.AgentRunning
	}

	return true
}

// A notice sequence shows its own header. A routine notice attached to
// a call shows with that call. Debug notices need the details view.
func (s *State) noticeVisible(it *Item) bool {
	if g := s.ToolGroup(it); g != nil {
		return g.Expanded || g.First == it.Key
	}

	return s.Details || it.Level != LevelDebug
}

// ShowsCompletion identifies visible end markers, including commands
// and child agents that finish in place. A tool status alone adds no
// output. In detailed mode a run updates its divider, with no end row.
func (it *Item) ShowsCompletion(details bool) bool {
	switch it.Kind {
	case KindFinish:
		return !details
	case KindShell:
		return it.Tool == ToolOK || it.Tool == ToolFailed || it.Tool == ToolStopped
	case KindAgent:
		switch it.Detail {
		case engine.AgentCompleted, engine.AgentInterrupted, engine.AgentErrored, engine.AgentShutdown, engine.AgentNotFound:
			return true
		}
	case KindReview:
		return it.Review != nil && !it.Review.Running
	}

	return false
}

// Live reports whether an item changes with time (spinners, elapsed times)
// and must not be served from a cache.
func (it Item) Live() bool {
	return (it.Kind == KindTurn && it.Pending) || (it.Kind == KindTool && (it.Tool == ToolRunning || it.Tool == ToolCalled)) ||
		(it.Kind == KindShell && it.Tool == ToolRunning) ||
		(it.Kind == KindRun && it.Status == core.StatusRunning) || (it.Kind == KindAgent && it.Detail == engine.AgentRunning) ||
		(it.Kind == KindReview && it.Review != nil && it.Review.Running)
}
