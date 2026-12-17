package session

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/persistent"
)

// Persistent mode (docs/design/persistent-mode.md): at effort persistent,
// a root session on a model whose catalog entry lists it tells the model
// so with Codex's developer messages. They go before the messages of each
// run, and into the live run when the effort changes during one: the
// instructions when the mode turns on (with Codex's replacement notice
// when other instructions may be in force), Codex's removal notice when it
// turns off, and at the start of each run while it is on, the run's time
// budget with its deadline, renewed during the run. The engine sends the
// effort as "disabled" (internal/engine/embedded, variant).
//
// What the history holds is known from the messages the runner recorded
// (core.DeveloperMessage), kept in the sidecar for a resume; a message sent
// into a run that ended before the runner recorded it goes again, if still
// needed, with the next run. A compaction keeps the messages
// (compaction.Developer). A rewind may cut them, so after one the state is
// unknown and the next run says it again in full, as Codex does when its
// baseline is lost; so does a fork of a parent in persistent mode, whose
// copied history may hold them.

// PersistentModes gives the session its models' persistent mode.
type PersistentModes interface {
	// Mode is the model's persistent mode; false when its catalog entry
	// does not list the effort.
	Mode(model string) (persistent.Mode, bool)
	// Fallback is the effort the model runs at in place of persistent:
	// its default, as Codex falls back.
	Fallback(model string) string
}

// SavedPersistent is what the session's history holds of persistent mode,
// kept in the sidecar.
type SavedPersistent struct {
	// Mode identifies the instructions in force (modeKey); "" when none
	// are, modeUnknown when the history may hold some.
	Mode string `json:"mode,omitempty"`
	// Budget says a run's budget may be in force.
	Budget bool `json:"budget,omitempty"`
	// Seen says the history has had the mode's messages, so a rewind may
	// have cut some.
	Seen bool `json:"seen,omitempty"`
}

// modeUnknown is a history that may hold instructions uah no longer knows.
const modeUnknown = "unknown"

// modeKey identifies instructions.
func modeKey(instructions string) string {
	sum := sha256.Sum256([]byte(instructions))

	return hex.EncodeToString(sum[:8])
}

// persistentState is the session's persistent mode. recorded is what the
// runner recorded; sent adds what the live run was sent since it started.
// The run's budget started at start and ends at deadline (zero: the run
// has none), and timer renews it.
type persistentState struct {
	modes           PersistentModes
	recorded, sent  SavedPersistent
	run             int
	start, deadline time.Time
	timer           *time.Timer
	// model and effort are what the live run sends, which a change the run
	// did not take leaves; budget identifies the budget in force (budgetKey).
	model, effort string
	budget        string
}

// budgetKey identifies a budget: its instructions and its clock.
func budgetKey(b *persistent.Budget) string {
	return modeKey(fmt.Sprintf("%s\x00%s\x00%d\x00%d", b.Instructions, b.DeadlineTemplate, b.Duration, b.Refresh))
}

// openPersistent restores what the sidecar keeps; a fork of a parent whose
// history may hold the mode's messages starts unknown
// (Options.InheritsPersistent).
func (s *Session) openPersistent(modes PersistentModes, sc Sidecar, inherits bool) {
	s.persistent.modes = modes
	if sc.Persistent != nil {
		s.persistent.recorded = *sc.Persistent
	} else if inherits {
		s.persistent.recorded = SavedPersistent{Mode: modeUnknown, Budget: true, Seen: true}
	}
	s.persistent.sent = s.persistent.recorded
	s.syncPersistentHistory()
}

// settlePersistent is next with effort persistent replaced by the model's
// fallback where the session cannot run it: on a subagent, and on a model
// whose catalog entry does not list it. The note says so ("": unchanged).
func (s *Session) settlePersistent(next Settings, modes PersistentModes) (Settings, string) {
	if next.Effort != EffortPersistent {
		return next, ""
	}
	if _, ok := persistentMode(modes, next.Model); ok && !s.subagent {
		return next, ""
	}
	fallback := SubagentEffort(EffortPersistent, next.Model, modes)
	next.Effort = fallback
	if s.subagent {
		return next, SubagentNote(fallback)
	}

	return next, fmt.Sprintf("%s does not list effort persistent: it runs at %s, its default", next.Model, fallback)
}

// SubagentNote is the notice of a subagent that runs effort in place of
// persistent.
func SubagentNote(effort string) string {
	return "a subagent does not run effort persistent: it runs at " + effort
}

// SubagentEffort is the effort a subagent's session runs at for effort:
// the model's fallback in place of persistent, which only a root session
// runs. The parent reports it, so it shows what the child runs.
func SubagentEffort(effort, model string, modes PersistentModes) string {
	if effort != EffortPersistent {
		return effort
	}
	if modes != nil {
		if f := modes.Fallback(model); f != "" && f != EffortPersistent {
			return f
		}
	}

	return "high"
}

func persistentMode(modes PersistentModes, model string) (persistent.Mode, bool) {
	if modes == nil {
		return persistent.Mode{}, false
	}

	return modes.Mode(model)
}

// settleRun runs the model's fallback in place of effort persistent when
// the model no longer has the mode, such as after a refresh of its list,
// so the request never goes at "disabled" without the instructions.
func (s *Session) settleRun() {
	if _, note := s.settlePersistent(s.settings, s.persistent.modes); note != "" {
		s.onSettings(s.settings) // settles them again, with the notice
	}
}

// wantPersistent is the mode the run runs in: false off it.
func (s *Session) wantPersistent() (persistent.Mode, bool) {
	p := &s.persistent
	if s.subagent || p.effort != EffortPersistent {
		return persistent.Mode{}, false
	}

	return persistentMode(p.modes, p.model)
}

// modeMessages turn the instructions on, replace them, or turn them off,
// as the history needs for the mode now, and note them as sent.
func (p *persistentState) modeMessages(mode persistent.Mode, on bool) []string {
	want := ""
	if on {
		want = modeKey(mode.Instructions)
	}
	cur := p.sent.Mode
	if want == cur {
		return nil
	}
	p.sent.Mode = want
	if want == "" {
		return []string{persistent.RemovalMessage()}
	}

	return []string{persistent.ModeMessage(mode.Instructions, cur != "")}
}

// persistentStart is what a run starts with: the mode's messages and,
// while it is on, its budget, which the run's timer renews.
func (s *Session) persistentStart(now time.Time) []core.UserInput {
	p := &s.persistent
	p.run++
	p.start = now // the budget's anchor, also when the mode turns on during the run
	p.model, p.effort = s.settings.Model, s.settings.Effort
	mode, on := s.wantPersistent()
	texts := p.modeMessages(mode, on)
	switch {
	case on && mode.Budget != nil:
		p.deadline, p.budget = now.Add(mode.Budget.Duration), budgetKey(mode.Budget)
		p.sent.Budget = true
		texts = append(texts, mode.Budget.Message(p.deadline))
		s.renewAfter(mode.Budget.Refresh)
	case p.sent.Budget:
		p.sent.Budget = false
		texts = append(texts, persistent.BudgetOffNotice)
	}

	s.syncPersistentHistory()

	return developerInputs(texts)
}

// persistentLive sends the live run what an effort or model change during
// it needs: the mode's messages, and the budget, from the run's start, or
// its end.
func (s *Session) persistentLive(now time.Time, effort, model bool) {
	p := &s.persistent
	if effort {
		p.effort = s.settings.Effort
	}
	if model {
		p.model = s.settings.Model
	}
	mode, on := s.wantPersistent()
	texts := p.modeMessages(mode, on)
	switch {
	case on && mode.Budget != nil && (p.deadline.IsZero() || p.budget != budgetKey(mode.Budget)):
		// A new budget, or another model's: in full, from the run's start.
		anchor := p.runStart(now, mode.Budget.Refresh)
		p.start, p.deadline, p.budget = anchor, anchor.Add(mode.Budget.Duration), budgetKey(mode.Budget)
		p.sent.Budget = true
		texts = append(texts, mode.Budget.Message(p.deadline))
		s.renewAfter(anchor.Add(mode.Budget.Refresh).Sub(now))
	case (!on || mode.Budget == nil) && p.sent.Budget:
		p.sent.Budget = false
		p.deadline, p.budget = time.Time{}, ""
		p.stopTimer()
		texts = append(texts, persistent.BudgetOffNotice)
	}
	s.sendPersistent(texts)
	s.syncPersistentHistory()
}

// runStart is when the live run's budget starts: the run's start, as
// Codex's turn start, or now when a renewal would already be due.
func (p *persistentState) runStart(now time.Time, refresh time.Duration) time.Time {
	start := p.start
	if start.IsZero() || refresh > 0 && now.Sub(start) >= refresh {
		start = now
	}

	return start
}

// renewAfter renews the run's budget after d (none for 0 or less, a
// budget that does not renew).
func (s *Session) renewAfter(d time.Duration) {
	p := &s.persistent
	p.stopTimer()
	if d <= 0 {
		return
	}
	run := p.run
	p.timer = time.AfterFunc(d, func() { s.post(evDo(func() { s.renewPersistent(run) })) })
}

// renewPersistent moves the live run's deadline, as Codex renews it on the
// first request after the interval, and sets the next renewal.
func (s *Session) renewPersistent(run int) {
	p := &s.persistent
	mode, on := s.wantPersistent()
	if run != p.run || s.state != StateRunning || !on || mode.Budget == nil || p.deadline.IsZero() {
		return
	}
	now := time.Now()
	p.start, p.deadline = now, now.Add(mode.Budget.Duration)
	s.sendPersistent([]string{mode.Budget.Renewal(p.deadline)})
	s.renewAfter(mode.Budget.Refresh)
}

func (s *Session) sendPersistent(texts []string) {
	if s.run == nil {
		return
	}
	for _, in := range developerInputs(texts) {
		_ = s.run.Send(in) // a run that ended takes none: the next run says what is still needed
	}
}

// endPersistentRun forgets what the run was sent and never recorded.
func (s *Session) endPersistentRun() {
	p := &s.persistent
	p.stopTimer()
	p.start, p.deadline, p.budget = time.Time{}, time.Time{}, ""
	p.sent = p.recorded
	s.syncPersistentHistory()
}

// syncPersistentHistory publishes whether the history may hold the mode's
// messages, for a fork (liveSettings): once it had some, a fork's copy may
// end before the notice that turned them off.
func (s *Session) syncPersistentHistory() {
	p := &s.persistent
	s.persistentHistory.Store(p.recorded.Seen || p.sent.Mode != "" || p.sent.Budget)
}

func (p *persistentState) stopTimer() {
	if p.timer != nil {
		p.timer.Stop()
		p.timer = nil
	}
}

// notePersistent records a developer message the runner recorded.
func (s *Session) notePersistent(text string) {
	p := &s.persistent
	before := p.recorded
	switch kind, body := persistent.Parse(text); kind {
	case persistent.KindMode:
		p.recorded.Mode = modeKey(body)
	case persistent.KindRemoved:
		p.recorded.Mode = ""
	case persistent.KindBudget, persistent.KindRenewal:
		p.recorded.Budget = true
	case persistent.KindBudgetOff:
		p.recorded.Budget = false
	case persistent.KindNone:
		return
	}
	p.recorded.Seen = true
	s.syncPersistentHistory()
	if p.recorded != before {
		s.savePersistent()
	}
}

// rewoundPersistent marks the history unknown after a rewind, which may
// have cut the mode's messages.
func (s *Session) rewoundPersistent() {
	p := &s.persistent
	if !p.recorded.Seen {
		return
	}
	p.recorded.Mode, p.recorded.Budget = modeUnknown, true
	p.sent = p.recorded
	s.syncPersistentHistory()
	s.savePersistent()
}

func (s *Session) savePersistent() {
	if s.sessionsDir == "" {
		return
	}
	saved := s.persistent.recorded
	s.warnIf(updateSidecar(s.sessionsDir, s.id, func(sc *Sidecar) bool {
		sc.Persistent = &saved

		return true
	}))
}

func developerInputs(texts []string) []core.UserInput {
	out := make([]core.UserInput, 0, len(texts))
	for _, text := range texts {
		out = append(out, core.UserInput{ID: uuid.NewString(), Text: text, Role: core.RoleDeveloper})
	}

	return out
}
