package state

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/session"
)

// Going back to an earlier message, as Codex's backtrack
// (codex-rs/tui/src/app_backtrack.rs, rust-v0.156.1): esc on an empty
// composer while idle primes it, a second esc selects your latest message,
// ↑ or k steps to earlier ones and ↓ or j to later ones, enter goes back
// to before the selected message and puts it in the composer, and esc or
// any other key cancels. /rewind selects at once. The transcript is cut when the
// session reports engine.Rewound.

// Backtrack is the selection while going back: Key is the selected user
// message's item.
type Backtrack struct {
	Key string
	// Earlier holds pending steps beyond the oldest loaded target.
	Earlier int
}

type (
	// BacktrackMove selects an earlier (-1) or later (+1) message.
	BacktrackMove struct{ Delta int }
	// BacktrackSelect goes back to before the selected message.
	BacktrackSelect struct{}
	// BacktrackCancel leaves the selection; nothing changes.
	BacktrackCancel struct{}
	// EffRewind goes back to before the message ID.
	EffRewind struct{ ID string }
)

func (EffRewind) effect() {}

const (
	backtrackPrimed = "esc again to edit a previous message"
	backtrackHint   = "editing a previous message · ↑/k earlier · ↓/j later · / search · enter edit from here · esc or any other key cancels"
	noBacktrack     = "No previous message to edit."
)

// onBacktrack handles the transcript search (transcriptsearch.go), the
// selection's intents, and esc on an empty composer while idle; ok is
// false for any other event.
func (s *State) onBacktrack(ev any) (effects []Effect, ok bool) {
	if effects, ok := s.onFind(ev); ok {
		return effects, true
	}
	if s.Backtrack != nil {
		return s.onSelecting(ev)
	}
	esc, isEsc := ev.(Esc)
	if !isEsc || !esc.Empty || !s.canBacktrack() {
		return nil, false
	}
	if s.escArmed.IsZero() || s.Now.Sub(s.escArmed) >= confirmWindow {
		s.escArmed, s.Status = s.Now, ""
		if s.OlderRuns > 0 || len(s.rewindTargets()) > 0 {
			s.Status = backtrackPrimed
		}

		return nil, true
	}
	s.escArmed, s.Status = time.Time{}, ""
	s.startBacktrack()

	return nil, true
}

// cmdRewind selects your latest message at once, as a second esc does.
func cmdRewind(s *State, _ string) []Effect {
	if len(s.Queue) > 0 {
		s.notice(session.LevelWarning, "/rewind waits until nothing is queued (↑ takes a queued message back)")

		return nil
	}
	s.startBacktrack()

	return nil
}

func (s *State) onSelecting(ev any) ([]Effect, bool) {
	switch e := ev.(type) {
	case BacktrackMove:
		s.moveBacktrack(e.Delta)
	case BacktrackSelect:
		return s.selectBacktrack(), true
	case BacktrackCancel, Esc:
		s.Backtrack, s.Status = nil, ""
	default:
		return nil, false
	}

	return nil, true
}

// canBacktrack reports whether esc may start going back: a session is
// open and idle with nothing queued. A running /review is not idle: esc
// stops it instead.
func (s *State) canBacktrack() bool {
	return !s.Busy && !s.ShellRunning() && !s.ReviewRunning() && len(s.Queue) == 0 && s.SessionID != ""
}

func (s *State) startBacktrack() {
	targets := s.rewindTargets()
	if len(targets) == 0 {
		if s.OlderRuns > 0 {
			s.Backtrack, s.Status = &Backtrack{Earlier: 1}, "Loading earlier messages…"

			return
		}
		s.Backtrack, s.Status = nil, ""
		s.notice(session.LevelInfo, noBacktrack)

		return
	}
	s.Backtrack, s.Status = &Backtrack{Key: targets[len(targets)-1]}, backtrackHint
}

// resumeBacktrack consumes only newly prepended, distinct rows. Earlier
// counts steps before the oldest loaded target. A delivery at the live
// end cannot satisfy a request for an older message.
func (s *State) resumeBacktrack(added int) {
	b := s.Backtrack
	if b == nil || b.Earlier == 0 {
		return
	}
	for i := added - 1; i >= 0 && b.Earlier > 0; i-- {
		if it := &s.Items[i]; it.Kind == KindUser && it.Input == InputDelivered {
			b.Key = it.Key
			b.Earlier--
		}
	}
	if b.Earlier > 0 && s.OlderRuns > 0 {
		return
	}
	if b.Key == "" {
		s.Backtrack, s.Status = nil, ""
		s.notice(session.LevelInfo, noBacktrack)

		return
	}
	// A request beyond the beginning stays on the oldest available row.
	b.Earlier, s.Status = 0, backtrackHint
}

// Delivered prompt keys survive eviction. Read the selected page before
// offering the prompt and any attached images to the composer.
func (s *State) rewindTargets() []string {
	var out []string
	for i := range s.Items {
		it := &s.Items[i]
		if it.Kind == KindHistoryPage {
			out = append(out, s.archive.span(it.Key).users...)
		} else if it.Kind == KindUser && it.Input == InputDelivered {
			out = append(out, it.Key)
		}
	}

	return out
}

func (s *State) moveBacktrack(delta int) {
	if s.Backtrack.Key == "" {
		// One step selects the first delivered message. Later keys
		// still count while pages without a target are loading.
		s.Backtrack.Earlier = max(1, s.Backtrack.Earlier-delta)

		return
	}
	if s.Backtrack.Earlier > 0 && delta <= s.Backtrack.Earlier {
		s.Backtrack.Earlier -= delta
		if s.Backtrack.Earlier == 0 {
			s.Status = backtrackHint
		}

		return
	}
	delta -= s.Backtrack.Earlier
	s.Backtrack.Earlier = 0
	targets := s.rewindTargets()
	at := slices.Index(targets, s.Backtrack.Key)
	if at < 0 {
		s.Backtrack, s.Status = nil, ""

		return
	}
	if at+delta < 0 && s.OlderRuns > 0 {
		s.Backtrack.Earlier = -(at + delta)
		s.Status = "Loading earlier messages…"
	} else {
		s.Status = backtrackHint
	}
	at = min(max(at+delta, 0), len(targets)-1)
	s.Backtrack.Key = targets[at]
}

// selectBacktrack asks the session to go back and puts the message, with
// its images, in the composer, as Codex reopens the prompt for editing.
func (s *State) selectBacktrack() []Effect {
	if s.Backtrack.Earlier > 0 || s.archive.cold[s.Backtrack.Key] != 0 {
		return nil
	} // the requested target is still being read
	it, ok := s.Item(s.Backtrack.Key)
	s.Backtrack, s.Status = nil, ""
	if !ok {
		return nil
	}
	s.archive.rewind = it.Key
	s.toBottom()
	draft, _ := s.onImages(DraftRestored{Text: cmp.Or(it.Raw, it.Text)})

	return append([]Effect{EffRewind{ID: strings.TrimPrefix(it.Key, "msg:")}}, draft...)
}

// onRewound cuts the transcript at the message the session went back to:
// it and everything after it leave, as Codex's transcript ends before the
// reverted turn.
func (s *State) onRewound(e engine.Rewound) {
	s.archive.rewind = ""
	s.setContextUsed(e.Tokens)
	i, ok := s.index.at("msg:" + e.MessageID)
	if !ok {
		return
	}
	prompt := s.Items[i].Kind == KindUser
	for _, it := range s.Items[i:] {
		s.countRunningShell(&it, -1)
		delete(s.index.keys, it.Key)
	}
	clear(s.Items[i:])
	s.Items = s.Items[:i]
	s.index.cut(i)
	if prompt {
		s.removeTaskRules()
	}
	s.cutArchive(len(s.Items))
	s.forgetImages()
	s.streaming = nil // a rewind needs an idle session, so none is left; none may outlive its item
	s.agentIDs = slices.DeleteFunc(s.agentIDs, func(id string) bool {
		_, kept := s.Item("agent:" + id)

		return !kept
	})
	s.refoldCut()
	s.toBottom()
	s.notice(LevelDebug, "went back to before a message; what followed left the context and stays in the session file")
	s.RefillAfterRewind = s.needsRewindPage(len(s.Items))
}

// Task rules precede the whole batch of delivered inputs. On a rewind
// the session holds earlier inputs for its next run (embedded.rewindPoint).
// Keep their transcript rows, removing just the rules it will recalculate.
func (s *State) removeTaskRules() {
	end := len(s.Items)
	for end > 0 && s.Items[end-1].Input == InputDelivered {
		end--
	}
	first := end
	for first > 0 && s.Items[first-1].taskRule {
		first--
	}
	if first == end {
		return
	}
	if g := s.Items[first].group; g != nil && g.First != s.Items[first].Key {
		s.rebuildGroups(s.Order(g.First), first, g.Expanded)
	}
	for _, it := range s.Items[first:end] {
		delete(s.index.keys, it.Key)
	}
	s.Items = slices.Delete(s.Items, first, end)
	s.index.cut(first)
	for i := first; i < len(s.Items); i++ {
		s.index.appendItem(&s.Items[i], i)
	}
}

// needsRewindPage checks the retained rows after a cut. Each subsequent
// page need only check the prefix it added. During saved history replay
// OlderRuns is still zero, so a resume never starts this work.
func (s *State) needsRewindPage(added int) bool {
	if s.OlderRuns == 0 || s.Details {
		return false
	}
	for i := added - 1; i >= 0; i-- {
		if s.TranscriptVisible(&s.Items[i]) {
			return false
		}
	}

	return true
}

// New output or a previously hidden row becoming visible can fill the
// window while a page is in flight. Its arrival must not request another.
func (s *State) noteRewindRow(it *Item) {
	if s.RefillAfterRewind && s.TranscriptVisible(it) {
		s.RefillAfterRewind = false
	}
}
