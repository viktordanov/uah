package state

import (
	"fmt"
	"strings"
	"time"

	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/session"
)

// ContextLeft is Codex's "N% context left": the last response's tokens
// against the model's window. ok is false before the first response and
// right after a compaction.
func (s State) ContextLeft() (percent int, ok bool) {
	if s.ContextUsed <= 0 {
		return 0, false
	}
	window := compaction.ContextWindow(s.Settings.Model, s.Settings.ContextWindow, s.Windows)

	return compaction.PercentLeft(s.ContextUsed, window), true
}

// A zero from a compaction or rewind prevents an older page from
// restoring usage that no longer describes the current context.
func (s *State) setContextUsed(used int64) {
	s.ContextUsed, s.contextSet = used, true
}

// noteUsage records the context a response used.
func (s *State) noteUsage(e core.ModelResponded) {
	if used := session.ResponseContext(e); used > 0 {
		s.setContextUsed(used)
	}
}

// onEngineEvent handles the engine's own events and reports whether ev was one.
func (s *State) onEngineEvent(ev core.Event) bool {
	switch e := ev.(type) {
	case engine.CompactionStarted:
		s.live().Aside = &Wait{What: "Compacting the context", Since: e.At}
		if e.Trigger == compaction.TriggerClear {
			return true // /clear already said so
		}
		text := "Compacting the context"
		if e.Trigger == compaction.TriggerAuto {
			text += " (automatic: the context is nearly full)"
		}
		// One line, updated in place when it ends, that joins the group of
		// calls before it.
		s.compacting, s.compactSince = s.routine(session.LevelInfo, text), e.At
	case engine.Compacted:
		s.live().Aside = nil
		s.onCompacted(e)
	case engine.Reconnecting:
		s.live().Retry = &e
		s.notice(LevelDebug, fmt.Sprintf("reconnecting, attempt %d of %d: %s", e.Attempt, e.MaxAttempts, e.Reason))
	case engine.ReconnectEnded:
		s.live().Retry = nil
	case engine.EffortUpdatesOff, engine.AutoCompactionStopped, engine.InputTransformed:
		s.warnText(ev)
	case engine.ModelProgress:
		s.onProgress(e)
	case engine.AutoReviewing:
		s.live().Aside = &Wait{What: "Auto-reviewing the command · " + s.shownCommand(e.Command), Since: e.At}
	case engine.AutoReviewed:
		s.live().Aside = nil
		s.onAutoReviewed(e)
	case engine.AgentUpdated:
		s.onAgentUpdated(e)
	case engine.AgentActivity:
		s.onAgentActivity(e)
	case engine.ShellUpdated:
		s.onShellUpdated(e)
	case engine.ToolBridgeCalled:
		s.onBridgeCalled(e)
	case engine.PatchApplied:
		s.onPatchApplied(e)
	case engine.ToolOutput:
		s.onToolOutput(e)
	case engine.QuestionsAnswered:
		s.onQuestionsAnswered(e)
	case engine.Rewound:
		s.onRewound(e)
	case engine.WebSearch:
		s.onWebSearch(e)
	default:
		return s.onStream(ev)
	}

	return true
}

// cmdClear drops the context and stays in the same session: the screen
// clears, and the agent's next request starts fresh. /new starts a new
// session instead.
func cmdClear(s *State, _ string) []Effect {
	s.resetItems()
	s.setContextUsed(0)
	s.toBottom()
	s.OlderRuns, s.replayed = 0, nil
	s.forgetImages()
	s.notice(session.LevelInfo, "Context cleared: the agent starts fresh in this session. The session keeps its history; /new starts a new session")

	return []Effect{EffClear{}}
}

// cmdCompact compacts; its argument is what the summary should focus on,
// as Claude Code's /compact [instructions].
func cmdCompact(_ *State, args string) []Effect {
	return []Effect{EffCompact{Focus: args}}
}

// onCompacted reports a compaction that ended.
func (s *State) onCompacted(e engine.Compacted) {
	if e.Trigger == compaction.TriggerClear {
		if e.Interrupted || e.Err != "" {
			s.compacted(e, e.Err == "")

			return
		}
		s.setContextUsed(0)
		s.put(Item{Kind: KindNotice, Key: s.nextKey("notice"), Level: LevelDebug, Text: "context cleared", contextCut: true})

		return
	}
	if e.Err != "" {
		s.compacted(e, false) // the user may need to act: a line of its own

		return
	}
	s.compacted(e, true)
	if e.Interrupted {
		return
	}
	s.setContextUsed(0)
	if e.Warning != "" {
		s.notice(session.LevelWarning, e.Warning)
	}
	if e.Summary != "" && (e.Stats == nil || e.Stats.Strategy != compaction.StrategyElide) {
		s.notice(LevelDebug, "summary: "+e.Summary) // a provider's compaction has none
	}
}

// compacted turns the compaction's line into how it ended, in place, or
// adds the line when its start was not seen. Routine lines join the group
// of calls before them; a failure stands on its own.
func (s *State) compacted(e engine.Compacted, routine bool) {
	level, text := session.LevelInfo, compactedText(e)
	if !routine {
		level = session.LevelWarning
	}
	if e.Err == "" && !e.Interrupted && !s.compactSince.IsZero() && e.At.After(s.compactSince) {
		took := e.At.Sub(s.compactSince).Round(time.Second).String()
		if strings.HasSuffix(took, "m0s") {
			took = strings.TrimSuffix(took, "0s")
		}
		if strings.HasSuffix(took, "h0m") {
			took = strings.TrimSuffix(took, "0m")
		}
		text += " · " + took
	}
	key := s.compacting
	s.compacting, s.compactSince = "", time.Time{}
	if key != "" && s.messageSince(key) {
		// A saved session has only the end, after the message: put the
		// line there live too, so a resumed session groups it the same.
		s.update(key, func(it *Item) { it.Level, it.Text, it.Routine = LevelDebug, "compaction started", false })
		key = ""
	}
	if key != "" && s.update(key, func(it *Item) { it.Level, it.Text, it.Routine = level, text, routine }) {
		return
	}
	s.put(Item{Kind: KindNotice, Key: s.nextKey("notice"), Level: level, Text: text, Routine: routine})
}

// compactingNext is what the session says when /compact waits for the
// run's next request (session.onCompact).
const compactingNext = "Compacting the context before the next model request"

// messageSince reports whether a user's message came after item key.
func (s *State) messageSince(key string) bool {
	i, ok := s.index.at(key)
	if !ok {
		return false
	}
	for i++; i < len(s.Items); i++ {
		if s.Items[i].Kind == KindUser {
			return true
		}
	}

	return false
}

// compactedText says how a compaction ended.
func compactedText(e engine.Compacted) string {
	switch {
	case e.Interrupted:
		return "Compaction interrupted"
	case e.Err != "":
		return e.Trigger.Verb() + " failed: " + e.Err
	case e.Stats != nil && e.Stats.Strategy == compaction.StrategyElide:
		return fmt.Sprintf("Old tool outputs elided to save context (%d in all)", e.Stats.Elided)
	}
	text := "Context compacted"
	if e.Stats != nil && e.Stats.Strategy == compaction.StrategyRemote {
		text += " by the provider"
	}
	if e.Trigger == compaction.TriggerAuto {
		text += " (automatic)"
	}

	return text
}

// warnText shows an engine event that has a line of its own as a warning.
func (s *State) warnText(ev core.Event) {
	if w, ok := ev.(interface{ Text() string }); ok {
		s.notice(session.LevelWarning, w.Text())
	}
}
