package session

import (
	"path/filepath"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/engine"
)

type cmdCompact struct{ focus string }

// Compact summarizes the context, keeping every user message verbatim: before
// the live run's next model request, or before the next run's first one when
// the session is idle. The engine reports it with engine.CompactionStarted
// and engine.Compacted.
func (s *Session) Compact() error { return s.CompactWith("") }

// CompactWith is Compact with focus instructions for the summary, as Claude
// Code's /compact <instructions>.
func (s *Session) CompactWith(focus string) error {
	_, err := call[struct{}](s, cmdCompact{focus: focus})

	return err
}

func (s *Session) onCompact(focus string) {
	s.compactPending, s.compactFocus = true, focus
	if s.state == StateRunning && s.run != nil && s.run.Compact(focus) == nil {
		s.emit(Notice{At: time.Now(), Level: LevelInfo, Message: "Compacting the context before the next model request"})

		return
	}
	s.emit(Notice{At: time.Now(), Level: LevelInfo, Message: "The context will be compacted before the next message"})
}

type cmdClear struct{}

// Clear drops the context, as /clear does, and stays in the same session:
// the model's next request starts fresh after the system prompt, while the
// session file keeps the history. It applies before the live run's next
// model request, or before the next run's first one when the session is
// idle. The engine reports it as a compaction with the clear trigger.
func (s *Session) Clear() error {
	_, err := call[struct{}](s, cmdClear{})

	return err
}

func (s *Session) onClear() {
	s.clearPending, s.clearID = true, uuid.NewString()
	s.clearGoal(false) // as Codex's /clear starts a thread without one
	s.dropShellRecords()
	if s.state == StateStarting {
		s.startClearAt = len(s.startSteers) + 1
	} else if s.state == StateRunning && s.run != nil {
		s.forwardClear()
	}
}

func (s *Session) forwardClear() {
	if !s.prepareLive(nil) {
		_ = s.run.Clear(s.clearID) // a run that ended already leaves it to the next
	}
}

// A manual summary is consumed when it starts. A clear stays pending
// across failures, including a failure to append its record.
func (s *Session) noteCompaction(e core.Event) {
	switch v := e.(type) {
	case engine.CompactionStarted:
		if v.Trigger == compaction.TriggerManual {
			s.compactPending, s.compactFocus = false, ""
		}
	case engine.Compacted:
		if v.Trigger == compaction.TriggerClear && v.Err == "" && !v.Interrupted {
			s.acceptClear(v.ClearID)
		}
	}
}

// A newer /clear can arrive while a previous one starts.
func (s *Session) acceptClear(id string) {
	if id == "" || s.clearID == "" || id == s.clearID {
		s.clearPending, s.clearID = false, ""
	}
}

// withCompactions adds the session's saved compactions to its loaded runs as
// engine.Compacted events, each in the run it happened in and in time order,
// so a reloaded transcript shows them. The runner's events.jsonl stays as
// the runner wrote it; the compaction log is the source.
func withCompactions(stateDir, id string, runs []LoadedRun) ([]LoadedRun, error) {
	if len(runs) == 0 {
		return runs, nil
	}
	records, _, err := compaction.OpenLog(filepath.Join(stateDir, "sessions"), id).Records()
	if err != nil {
		return nil, err
	}
	for i := range records {
		place(runs, savedCompaction(&records[i]))
	}

	return runs, nil
}

func savedCompaction(rec *compaction.Record) engine.Compacted {
	return engine.Compacted{At: rec.At, Trigger: rec.Trigger, Summary: rec.Summary, Stats: rec.Stats}
}

// place adds an event to the run it happened in, the last one that started
// before it, among that run's events in time order.
func place(runs []LoadedRun, ev core.Event) {
	at := ev.OccurredAt()
	i := len(runs) - 1
	for i > 0 && runs[i].Record.Result.StartedAt.After(at) {
		i--
	}
	events := runs[i].Events
	j := slices.IndexFunc(events, func(e core.Event) bool { return e.OccurredAt().After(at) })
	if j < 0 {
		j = len(events)
	}
	runs[i].Events = slices.Insert(events, j, ev)
}
