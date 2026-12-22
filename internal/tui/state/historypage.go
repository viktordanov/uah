package state

import (
	"context"
	"time"

	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/session"
)

// HistoryPrepended adds a page of older records without rebuilding the
// live tail. Remaining is the cursor's length after the read.
type HistoryPrepended struct {
	Runs       []session.LoadedRun
	Remaining  int
	OlderStats session.RunStats // indexed totals for the remaining directories
	Err        error
	prepared   *State
	source     *HistorySource
	matches    []string
	query      string
}

// PrepareHistory replays a deferred page on the reader's goroutine. Each
// successful read strictly reduces the cursor length, so generated keys
// cannot collide with another page or with notices arriving in the live tail.
func PrepareHistory(ctx context.Context, now time.Time, home string, h HistoryLoaded) (HistoryPrepended, error) {
	older := New(now)
	older.Home = home
	older.replayPage = h.OlderRuns + 1
	older.replayHistory(ctx, HistoryLoaded{SessionID: h.SessionID, Runs: h.Runs})
	if err := ctx.Err(); err != nil {
		return HistoryPrepended{}, err
	}

	return HistoryPrepended{prepared: &older, Remaining: h.OlderRuns, OlderStats: h.OlderStats}, nil
}

// loadHistory rebuilds the transcript from saved runs.
func (s *State) loadHistory(h HistoryLoaded) {
	s.replayHistory(context.Background(), h)
}

func (s *State) replayHistory(ctx context.Context, h HistoryLoaded) {
	s.resetTranscript()
	s.SessionID = h.SessionID
	for _, run := range h.Runs {
		if ctx.Err() != nil {
			return
		}
		res := run.Record.Result
		s.loadedWorkspace = res.Request.Workspace
		s.onRunEvent(core.RunStarted{At: res.StartedAt, RunID: res.Request.RunID, SessionID: res.Request.SessionID})
		var rewinds []core.Event // after the run, as they happened
		for _, e := range run.Events {
			if ctx.Err() != nil {
				return
			}
			if s.collectNotice(e) {
				continue
			}
			if _, ok := e.(engine.Rewound); ok {
				rewinds = append(rewinds, e)
			} else if !s.onEngineEvent(e) {
				s.onRunEvent(e)
			}
		}
		s.noticeTail = ""
		if run.Record.Complete {
			s.onRunEvent(core.RunFinished{At: res.StartedAt.Add(res.Wall), Result: res})
		} else {
			s.finishRun(core.Result{Request: res.Request, Status: core.StatusRunning})
		}
		for _, e := range rewinds {
			s.onEngineEvent(e)
		}
	}
	s.withDeferred(h.OlderRuns, h.OlderStats)
	s.Live = nil
	s.settleLoaded() // a saved run's end and its subagents' are not news
	s.runErr, s.pending, s.unread = "", nil, nil
}

// Keep actual totals separately while paging. A missing summary can
// change any counter, including a peak that cannot be subtracted.
func (s *State) withDeferred(remaining int, stats session.RunStats) {
	s.OlderRuns = remaining
	// A hint lasts only while that run is deferred. Actual replay,
	// including a reset to zero, or a live update always takes priority.
	if !s.contextSet {
		s.ContextUsed = stats.ContextHint
	}
	if remaining == 0 {
		s.archive.seen = nil
		s.replayed = nil

		return
	}
	actual := s.Totals
	s.replayed = &actual
	s.Totals.Runs += remaining
	if stats.Prior {
		s.Totals.Runs++
	}
	s.Totals.Merge(stats)
}

const historyFailure = "Could not read older messages. Scroll up or search to retry."

func (s *State) dismissHistoryFailure() {
	if s.Toast != nil && s.Toast.Text == historyFailure {
		s.Toast = nil
	}
}

// Build the prefix separately. A queued input, active run, context meter,
// text selection or pinned last row can change while the page is read.
// Synchronous replay can continue the live key sequence directly.
func (s *State) prependHistory(e HistoryPrepended) (State, []Effect) {
	if e.source != nil && e.source.page != 0 {
		return s.restorePage(e)
	}
	if s.OlderRuns == 0 {
		return *s, nil
	}
	if e.Err != nil {
		s.clearPendingScroll()
		// Avoid claiming a complete search or letting enter apply the
		// loaded edge instead of the earlier requested rewind target.
		if s.Backtrack == nil || s.Backtrack.Earlier > 0 {
			// A scroll read may fail after an empty search took the
			// keyboard. Only an active query depends on this page.
			if s.Backtrack != nil || (s.Find != nil && s.Find.Searching) {
				s.Find, s.Backtrack, s.Status = nil, nil, ""
			}
			s.ShowToast(historyFailure, s.Now)
		}
		s.notice(session.LevelError, "Older messages unavailable. "+e.Err.Error())

		return *s, nil
	}
	s.dismissHistoryFailure()
	older := e.prepared
	if older == nil {
		replay := New(s.Now)
		replay.Home = s.Home
		replay.nextNoticeN = s.nextNoticeN
		replay.loadHistory(HistoryLoaded{SessionID: s.SessionID, Runs: e.Runs})
		s.nextNoticeN = replay.nextNoticeN
		older = &replay
	}
	added := s.prependItems(older, e.Remaining > 0, e.source)
	if e.source != nil && added > 0 {
		s.archivePage(e, added)
	}
	if !s.contextSet && older.contextSet {
		s.setContextUsed(older.ContextUsed)
	}
	if s.replayed != nil {
		s.Totals = *s.replayed
	}
	s.Totals.Runs += older.Totals.Runs
	s.Totals.Merge(older.Totals.RunStats)
	s.withDeferred(e.Remaining, e.OlderStats)
	if s.RefillAfterRewind {
		s.RefillAfterRewind = s.needsRewindPage(added)
	}
	// Move from the pinned row before follow can drop it.
	s.continueScroll()
	s.resumeBacktrack(added)
	if s.Find != nil && s.Find.Searching && s.OlderRuns == 0 {
		effects := s.find()

		return *s, effects
	}

	return *s, nil
}

func (s *State) prependItems(older *State, more bool, source *HistorySource) int {
	items := older.Items[:0]
	var ids []string
	for i := range older.Items {
		it := &older.Items[i]
		if _, exists := s.index.at(it.Key); exists || s.archive.cold[it.Key] != 0 || s.archive.seen[it.Key] != 0 {
			if source != nil {
				if source.skip == nil {
					source.skip = make(map[string]bool)
				}
				source.skip[it.Key] = true
			}

			continue // an item in both pages keeps the newer update
		}
		if it.Agent != nil {
			id := it.Agent.ID
			ids = append(ids, id)
			s.seen = copyAgentTime(s.seen, older.seen, id)
			s.stale = copyAgentTime(s.stale, older.stale, id)
		}
		// Prefix keys are already unique and absent from the live tail.
		// Avoid scanning the growing queue on every item of a full search.
		if s.needsLinks(it) {
			s.unlinked = append(s.unlinked, it.Key)
		}
		s.countRunningShell(it, 1)
		// Replaying a reference cannot put a missing image back in the store.
		s.noteImages(it, false)
		items = append(items, *it)
	}
	s.Items = s.itemHead.prepend(s.Items, items, more)
	s.agentIDs = s.agentHead.prepend(s.agentIDs, ids, more)
	s.index.first -= len(items)
	var prompts []int
	for i := range items {
		s.index.set(items[i].Key, i)
		if items[i].promptBoundary() {
			prompts = append(prompts, s.ItemOffset(i))
		}
	}
	s.index.prompts = s.index.promptHead.prepend(s.index.prompts, prompts, more)
	if len(items) != len(older.Items) || s.groupingChanged(older) {
		// A duplicate call or a newly visible summary changes the
		// boundaries. Re-form only the prepended groups.
		s.rebuildGroups(0, len(items), false)
		s.refoldRange(0, len(items))
	}

	return len(items)
}

func (s *State) groupingChanged(older *State) bool {
	return s.ShowReasoning != older.ShowReasoning || s.NoEditGroups != older.NoEditGroups ||
		s.NoAdvisorGroups != older.NoAdvisorGroups || s.NoAgentGroups != older.NoAgentGroups
}

func copyAgentTime(dst, src map[string]time.Time, id string) map[string]time.Time {
	if t, ok := src[id]; ok {
		if dst == nil {
			dst = map[string]time.Time{}
		}
		dst[id] = t
	}

	return dst
}
