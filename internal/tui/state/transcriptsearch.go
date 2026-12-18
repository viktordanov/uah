package state

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/viktordanov/uah/internal/session"
)

// Searching the transcript: / while going back, or /search, opens a query
// in the status line. Your messages and the agent's answers that contain
// it, ignoring case, are found off the update loop (EffFindInTranscript)
// and the window shows the newest. While typing, ↑ and ↓ move between
// them; enter ends the query, and then ↑ or k go to an earlier match and
// ↓ or j to a later one. Enter then leaves the search and going back with
// the window scrolled back to the match, as if scrolled there (FindStay):
// no run is stopped and nothing is cut. Esc goes back to choosing a
// message to edit, on your message at or above the match, or leaves when
// going back is not possible. The window holds the match a third of the way down, whatever
// arrives below, and every line but the matches is drawn dim.

// TranscriptSearch is an open search of the transcript.
type TranscriptSearch struct {
	Query string
	// Browsing is after enter: the query is set and j and k move.
	Browsing bool
	// Keys are the items that contain the query, top to bottom; At is the
	// one shown, or -1 for none.
	Keys []string
	At   int
	// Searching is true while a search for the query is under way.
	Searching bool
	// The journal is replaced when a stream reset or rewind moves or
	// removes items. Prepends change first. Edits and appends do neither.
	positions *itemEdits
	first     int
	leaving   bool // Esc while the match's page is still loading
}

// Key is the item the search shows, or "" for none.
func (t *TranscriptSearch) Key() string {
	if t == nil || t.At < 0 || t.At >= len(t.Keys) {
		return ""
	}

	return t.Keys[t.At]
}

type (
	// FindOpen opens the search with a query, which may be empty.
	FindOpen struct{ Query string }
	// FindType edits the query: "\b" deletes its last character, and any
	// other text is appended.
	FindType struct{ Text string }
	// FindMove goes to an earlier (-1) or a later (+1) match.
	FindMove struct{ Delta int }
	// FindEnter ends the query; while browsing without a match it leaves
	// as esc does.
	FindEnter struct{}
	// FindStay leaves the search and going back with the window where the
	// last frame drew it: At is the line on its bottom row, Scroll the
	// lines below it, as Anchored reports them.
	FindStay struct {
		At     TextPos
		Scroll int
		Width  int
	}
	// FindEsc leaves the search for choosing a message to edit.
	FindEsc struct{}
	// FindCancel leaves the search and going back altogether (ctrl+c).
	FindCancel struct{}
	// Found are the items that contain a search's query.
	Found struct {
		Gen  int
		Keys []string
		Err  error
	}

	// EffFindInTranscript looks for Query in Docs off the update loop and
	// returns Found with Gen; a later search makes it stale.
	EffFindInTranscript struct {
		Gen   int
		Query string
		Docs  []SearchDoc
	}
)

func (EffFindInTranscript) effect() {}

// ContinueFind returns ownership of a partial snapshot to the reducer on
// the next update. No worker holds a reference to mutable transcript rows.
type ContinueFind struct {
	gen, next, end int
	docs           []SearchDoc
}

func (ContinueFind) effect() {}

// SearchDoc holds either an item's text or an evicted page to scan.
type SearchDoc struct {
	Key, Text string
	Page      *HistorySource
}

const findNoMatch = "no match"

// onFind handles the search's intents; ok is false for any other event.
func (s *State) onFind(ev any) ([]Effect, bool) {
	if open, ok := ev.(FindOpen); ok {
		s.Find, s.Backtrack, s.escArmed = &TranscriptSearch{Query: open.Query, At: -1}, nil, time.Time{}

		return s.find(), true
	}
	switch e := ev.(type) {
	case ContinueFind:
		return s.resumeFind(e.gen, &e, nil), true
	case Found:
		if e.Err != nil && s.Find != nil && s.Find.Searching && s.findGen == e.Gen {
			s.Find, s.Status = nil, ""
			s.ShowToast(historyFailure, s.Now)
			s.notice(session.LevelError, "Search interrupted. "+e.Err.Error())

			return nil, true
		}

		return s.resumeFind(e.Gen, nil, e.Keys), true
	}
	f := s.Find
	if f == nil {
		return nil, false
	}
	switch e := ev.(type) {
	case FindType:
		if e.Text == "\b" {
			r := []rune(f.Query)
			f.Query = string(r[:max(len(r)-1, 0)])
		} else {
			f.Query += e.Text
		}

		return s.find(), true
	case FindMove:
		if len(f.Keys) > 0 {
			f.At = min(max(f.At+e.Delta, 0), len(f.Keys)-1)
			s.revealFolded(f.Key())
		}
	case FindEnter:
		if f.Browsing {
			s.leaveFind()

			return nil, true
		}
		f.Browsing = true
	case FindEsc:
		s.leaveFind()

		return nil, true
	case FindStay:
		s.stayOn = f.Key() // a run that waited on the search folds open around it
		s.Find, s.Backtrack, s.Status = nil, nil, ""
		s.Anchor, s.Scroll, s.NewBelow = e.At, e.Scroll, false
		s.anchorLayout = layout{width: e.Width, details: s.Details, reasoning: s.ShowReasoning, noGroups: s.NoToolGroups, noFolds: s.NoRunFolds}
		s.follow()

		return nil, true
	case FindCancel:
		s.Find, s.Backtrack, s.Status = nil, nil, ""

		return nil, true
	case Esc:
		s.leaveFind()

		return nil, true
	default:
		return nil, false
	}
	s.Status = s.findHint()

	return nil, true
}

// find starts a search for the query, which makes any earlier one stale.
func (s *State) find() []Effect {
	f := s.Find
	s.findGen++
	f.Keys, f.At, f.Searching = nil, -1, f.Query != ""
	f.leaving = false
	s.Status = s.findHint()
	if f.Query == "" || s.OlderRuns > 0 { // wait for the full transcript before claiming a match count
		return nil
	}

	f.positions, f.first = s.index.edits, s.index.first

	return s.findDocs(ContinueFind{gen: s.findGen, end: len(s.Items)})
}

// resumeFind checks the snapshot both between collection steps and when
// the worker returns the matches. A closed or replaced search stays closed.
func (s *State) resumeFind(gen int, step *ContinueFind, keys []string) []Effect {
	f := s.Find
	if f == nil || !f.Searching || gen != s.findGen || s.OlderRuns > 0 {
		return nil
	}
	if f.positions != s.index.edits || f.first != s.index.first {
		return s.find()
	}
	if step != nil {
		return s.findDocs(*step)
	}
	f.Keys, f.Searching, f.At = keys, false, len(keys)-1
	s.revealFolded(f.Key())
	s.Status = s.findHint()

	return nil
}

// Bound the work on a keypress or page delivery, even for an import
// comprising one very large run. A live append cannot prolong the scan.
func (s *State) findDocs(step ContinueFind) []Effect {
	const batch = 512
	step.end = min(step.end, len(s.Items))
	stop := min(step.end, step.next+batch)
	for ; step.next < stop; step.next++ {
		it := &s.Items[step.next]
		if it.Kind == KindHistoryPage {
			span := &s.archive.pages[s.archive.cold[it.Key]-1]
			if span.query == s.Find.Query {
				// This page was read for the current search. Keep only
				// matching keys instead of snapshots of every message.
				for _, key := range span.hits {
					step.docs = append(step.docs, SearchDoc{Key: key, Text: span.query})
				}
			} else {
				step.docs = append(step.docs, SearchDoc{Page: span.source})
			}
		}
		if (it.Kind == KindUser || it.Kind == KindAssistant) && it.Text != "" {
			step.docs = append(step.docs, SearchDoc{Key: it.Key, Text: it.Text})
		}
	}
	if step.next < step.end {
		return []Effect{step}
	}

	return []Effect{EffFindInTranscript{Gen: step.gen, Query: s.Find.Query, Docs: step.docs}}
}

// leaveFind closes the search and goes back to choosing a message to
// edit, on your message at or above the match, when going back is
// possible; otherwise the window returns to the bottom.
func (s *State) leaveFind() {
	key := s.Find.Key()
	if s.archive.cold[key] != 0 && s.canBacktrack() {
		s.Find.leaving = true

		return
	}
	s.Find, s.Status = nil, ""
	if !s.canBacktrack() || (s.OlderRuns == 0 && len(s.rewindTargets()) == 0) {
		s.Backtrack = nil

		return
	}
	s.startBacktrack()
	if key == "" {
		return
	}
	at := s.Order(key)
	for _, k := range slices.Backward(s.rewindTargets()) {
		i := s.Order(k)
		if page := s.archive.cold[k]; page > 0 {
			i = s.Order(s.archive.pages[page-1].marker)
		}
		if i <= at {
			s.Backtrack.Key = k

			return
		}
	}
}

// findHint is the status line while searching.
func (s *State) findHint() string {
	f := s.Find
	var b strings.Builder
	b.WriteString("/" + f.Query)
	switch {
	case f.Query == "":
	case f.Searching:
		b.WriteString(" · searching…")
	case len(f.Keys) == 0:
		b.WriteString(" · " + findNoMatch)
	default:
		fmt.Fprintf(&b, " · %d of %d", f.At+1, len(f.Keys))
	}
	if f.Browsing {
		b.WriteString(" · ↑/k earlier · ↓/j later · enter stay here · esc back")
	} else {
		b.WriteString(" · ↑↓ move · enter done · esc back")
	}

	return b.String()
}

// FindIn returns the keys of the docs that contain query, ignoring case,
// in order. It stops early, returning nil, when stale reports true.
func FindIn(docs []SearchDoc, query string, stale func() bool) []string {
	query = strings.ToLower(query)
	var keys []string
	for i, d := range docs {
		if i%256 == 0 && stale != nil && stale() {
			return nil
		}
		if strings.Contains(strings.ToLower(d.Text), query) {
			keys = append(keys, d.Key)
		}
	}

	return keys
}

// cmdSearch opens the search, with the words after /search as the query.
func cmdSearch(s *State, args string) []Effect {
	effects, _ := s.onFind(FindOpen{Query: strings.TrimSpace(args)})

	return effects
}
