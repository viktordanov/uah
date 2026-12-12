package state

import (
	"time"

	"github.com/viktordanov/uagent/core"

	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/session"
)

// HistoryPrepended adds a page of older records without rebuilding the
// live tail. Remaining is the cursor's length after the read.
type HistoryPrepended struct {
	Runs      []session.LoadedRun
	Remaining int
	Err       error
}

// loadHistory rebuilds the transcript from saved runs.
func (s *State) loadHistory(h HistoryLoaded) {
	s.resetTranscript()
	s.SessionID = h.SessionID
	s.OlderRuns = h.OlderRuns
	s.Totals.Runs = h.OlderRuns
	s.Totals.Tokens = h.OlderTokens
	for _, run := range h.Runs {
		res := run.Record.Result
		s.loadedWorkspace = res.Request.Workspace
		s.onRunEvent(core.RunStarted{At: res.StartedAt, RunID: res.Request.RunID, SessionID: res.Request.SessionID})
		var rewinds []core.Event // after the run, as they happened
		for _, e := range run.Events {
			if _, ok := e.(engine.Rewound); ok {
				rewinds = append(rewinds, e)
			} else if !s.onEngineEvent(e) {
				s.onRunEvent(e)
			}
		}
		if run.Record.Complete {
			s.onRunEvent(core.RunFinished{At: res.StartedAt.Add(res.Wall), Result: res})
		} else {
			s.finishRun(core.Result{Request: res.Request, Status: core.StatusRunning})
		}
		for _, e := range rewinds {
			s.onEngineEvent(e)
		}
	}
	s.Live = nil
	s.settleLoaded() // a saved run's end and its subagents' are not news
	s.runErr, s.pending, s.unread = "", nil, nil
}

const historyFailure = "Could not read older messages. Scroll up or search to retry."

// Build the prefix separately. A queued input, active run, context meter,
// text selection or pinned last row can change while the page is read.
// Keys generated for older answers and notices start after the live tail.
func (s *State) prependHistory(e HistoryPrepended) (State, []Effect) {
	if s.OlderRuns == 0 {
		return *s, nil
	}
	pending := s.PendingScroll
	s.PendingScroll = 0
	if e.Err != nil {
		// Avoid claiming a complete search or letting enter apply the
		// loaded edge instead of the earlier requested rewind target.
		s.Find, s.Backtrack, s.Status = nil, nil, historyFailure
		s.notice(session.LevelError, "Older messages unavailable. "+e.Err.Error())

		return *s, nil
	}
	if s.Status == historyFailure {
		s.Status = ""
	}
	older := New(s.Now)
	older.nextNoticeN = s.nextNoticeN
	older.loadHistory(HistoryLoaded{SessionID: s.SessionID, Runs: e.Runs})
	s.nextNoticeN = older.nextNoticeN
	s.prependItems(&older)
	// The index already contributed all token totals and run counts.
	// Adjust the latter for converted history or a missing summary.
	s.Totals.Runs += older.Totals.Runs - (s.OlderRuns - e.Remaining)
	s.Totals.Turns += older.Totals.Turns
	s.Totals.ToolCalls += older.Totals.ToolCalls
	s.Totals.MaxParallel = max(s.Totals.MaxParallel, older.Totals.MaxParallel)
	s.Totals.Overlap += older.Totals.Overlap
	s.Totals.ToolBusy += older.Totals.ToolBusy
	s.OlderRuns = e.Remaining
	if pending > 0 && s.Backtrack == nil && s.Find == nil && !s.ViewShown() {
		// Move from the pinned row before follow can drop it. The next
		// frame may still need part of this step from another page.
		s.scrollBy(pending)
	}
	if b := s.Backtrack; b != nil && b.Earlier > 0 {
		if b.Key == "" {
			s.startBacktrack()
		} else {
			s.moveBacktrack(0)
		}
	}
	if s.Find != nil && s.Find.Searching && s.OlderRuns == 0 {
		effects := s.find()

		return *s, effects
	}

	return *s, nil
}

func (s *State) prependItems(older *State) {
	items := make([]Item, 0, len(older.Items)+len(s.Items))
	var ids []string
	for i := range older.Items {
		it := &older.Items[i]
		if _, exists := s.index[it.Key]; exists {
			continue // an item in both pages keeps the newer update
		}
		if it.Agent != nil {
			id := it.Agent.ID
			ids = append(ids, id)
			s.seen = copyAgentTime(s.seen, older.seen, id)
			s.stale = copyAgentTime(s.stale, older.stale, id)
		}
		s.noteLinks(it)
		s.noteImages(it, true)
		items = append(items, *it)
	}
	s.Items = append(items, s.Items...)
	if len(ids) > 0 {
		s.agentIDs = append(ids, s.agentIDs...)
	}
	for i := range s.Items {
		s.index[s.Items[i].Key] = i
	}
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
