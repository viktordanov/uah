package state

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/codereview"
	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/gitdiff"
	"github.com/viktordanov/uah/internal/session"
)

// /diff and /review, after Codex's: /diff shows the work tree's changes
// in the transcript, and /review runs a read-only reviewer over a target
// (the menu after "/review " picks it, reviewmenu.go) and shows its
// findings.

// Review is a /review's item: what it looks at, the reviewer's steps (its
// tool calls) while it runs and after, and then its findings, or how it
// ended.
type Review struct {
	Hint    string
	Running bool
	Started time.Time
	Ended   time.Time
	// Steps are the reviewer's latest tool calls, oldest first, shaped as
	// the session's own (KindTool items), at most maxReviewSteps; StepCount
	// counts every call it made.
	Steps       []Item
	StepCount   int
	Output      codereview.Output
	Interrupted bool
	Err         string
	// Limit is the limit that stopped the review, if one did.
	Limit session.ReviewLimit
	// Model and Effort are the reviewer's, and Tokens what it used: the sum
	// of its model responses while it runs, then its run's total.
	Model, Effort string
	Tokens        core.Tokens
	// Workspace is the session's, so paths can show relative to it.
	Workspace string
}

type (
	// EffDiff collects the changes of the work tree that holds Dir.
	EffDiff struct{ Dir string }
	// EffReview runs a review of Target (Session.Review).
	EffReview struct{ Target codereview.Target }
	// DiffShown carries /diff's changes, or why there are none.
	DiffShown struct {
		Diff gitdiff.Diff
		Err  error
	}
)

func (EffDiff) effect()   {}
func (EffReview) effect() {}

// cmdReviewName is /review's name, which the menu completes.
const cmdReviewName = "review"

func cmdDiff(s *State, _ string) []Effect { return []Effect{EffDiff{Dir: s.Settings.Workspace}} }

// cmdReview runs a review of the target its arguments name: uncommitted,
// branch <name>, commit <sha>, each with the rest as the user's extra
// instructions (branch names and SHAs have no spaces, so the first word
// is the target), or anything else as custom instructions, as Codex's
// /review <text> does. Without a complete target it puts the draft back
// for the menu to finish.
func cmdReview(s *State, args string) []Effect {
	if s.Reviewing != "" {
		s.notice(session.LevelWarning, "a review is already running; esc esc stops it")

		return nil
	}
	word, rest := cutWord(args)
	ref, text := cutWord(rest)
	var t codereview.Target
	switch {
	case args == "", (word == string(codereview.BaseBranch) || word == string(codereview.Commit)) && ref == "":
		return s.setDraft(strings.TrimSpace("/review "+word) + " ")
	case word == string(codereview.Uncommitted):
		t = codereview.Target{Kind: codereview.Uncommitted, Instructions: rest}
	case word == string(codereview.BaseBranch):
		t = codereview.Target{Kind: codereview.BaseBranch, Branch: ref, Instructions: text}
	case word == string(codereview.Commit):
		t = s.commitTarget(ref)
		t.Instructions = text
	default:
		t = codereview.Target{Kind: codereview.Custom, Instructions: args}
	}
	s.Menu.Review = nil // the branches and commits are read again next time

	return []Effect{EffReview{Target: t}}
}

// cutWord splits text at its first space, tab, or line break: the first
// word, and the rest without the space around it. Only ASCII spaces
// split, which a git ref cannot have; a branch may have a no-break space.
func cutWord(text string) (word, rest string) {
	text = strings.Trim(text, wordSpace)
	i := strings.IndexAny(text, wordSpace)
	if i < 0 {
		return text, ""
	}

	return text[:i], strings.Trim(text[i:], wordSpace)
}

// wordSpace separates /review's target from its instructions.
const wordSpace = " \t\r\n"

// commitTarget is the commit a SHA or its prefix names, with its subject
// when the menu listed it.
func (s *State) commitTarget(ref string) codereview.Target {
	if s.Menu.Review != nil {
		for _, c := range s.Menu.Review.Commits {
			if strings.HasPrefix(c.SHA, ref) {
				return codereview.Target{Kind: codereview.Commit, SHA: c.SHA, Title: c.Subject}
			}
		}
	}

	return codereview.Target{Kind: codereview.Commit, SHA: ref}
}

// onReview handles /diff's result, the review menu's lists, and the
// session's review events, and reports whether ev was one.
func (s *State) onReview(ev any) bool {
	switch e := ev.(type) {
	case DiffShown:
		s.showDiff(e)
	case ReviewTargetsLoaded:
		s.Menu.Review, s.Menu.reviewLoading = &e, false
	case session.ReviewStarted:
		s.Reviewing = e.ID
		s.put(Item{Kind: KindReview, Key: "review:" + e.ID, Review: &Review{
			Hint: e.Hint, Running: true, Started: e.At, Model: e.Model, Effort: e.Effort, Workspace: s.Settings.Workspace,
		}})
	case session.ReviewActivity:
		s.updateReview(e.ID, func(r *Review) { s.reviewStep(r, e.Event) })
	case session.ReviewFinished:
		if s.Reviewing == e.ID {
			s.Reviewing = ""
		}
		s.endReview(e)
		s.updateReview(e.ID, func(r *Review) {
			r.Running, r.Ended = false, e.At
			r.Output, r.Interrupted, r.Err, r.Limit = e.Output, e.Interrupted, e.Err, e.Limit
			if e.Tokens != (core.Tokens{}) {
				r.Tokens = e.Tokens // else the sum so far: a run that ended without a result
			}
			r.Steps = slices.Clone(r.Steps)
			for i := range r.Steps {
				if r.Steps[i].Tool == ToolCalled || r.Steps[i].Tool == ToolRunning {
					r.Steps[i].Tool = ToolStopped
				}
			}
		})
	default:
		return false
	}

	return true
}

// maxReviewSteps is how many of the reviewer's tool calls a review keeps
// for the detailed view: the latest, and any still running.
const maxReviewSteps = 100

// reviewStep folds one of the reviewer's events into the review: a tool
// call as a new step, its start and end into that step, and a model
// response's tokens into the running total; a failed command's output
// gives its step the line that says why (and tells a search that failed
// from one that found nothing). Steps is copied before it
// changes, so an earlier state keeps its own.
func (s *State) reviewStep(r *Review, ev core.Event) {
	step := func(callID string, fn func(*Item)) {
		if i := slices.IndexFunc(r.Steps, func(it Item) bool { return it.Key == "call:"+callID }); i >= 0 {
			r.Steps = slices.Clone(r.Steps)
			fn(&r.Steps[i])
		}
	}
	switch e := ev.(type) {
	case core.ToolCalled:
		r.Steps = append(slices.Clip(r.Steps), s.toolCall(e)) // a new array
		r.StepCount++
		if len(r.Steps) > maxReviewSteps {
			// The oldest finished call goes; a call still running stays,
			// so its end still finds it.
			i := max(slices.IndexFunc(r.Steps, func(it Item) bool { return it.Tool != ToolCalled && it.Tool != ToolRunning }), 0)
			r.Steps = slices.Delete(r.Steps, i, i+1)
		}
	case core.ToolStarted:
		step(e.CallID, func(it *Item) { it.Tool, it.Started = ToolRunning, e.At })
	case core.ToolFinished:
		state := ToolOK
		if !e.OK {
			state = ToolFailed
		}
		step(e.CallID, func(it *Item) { it.Tool, it.Detail, it.Duration = state, e.Detail, e.Duration })
	case engine.ToolOutput:
		step(e.CallID, func(it *Item) { it.ErrorLine = errorLine(e) })
	case core.ModelResponded:
		r.Tokens = r.Tokens.Add(e.Usage)
	}
}

// waitingAfter is how long a step runs before the review says it waits
// on it.
const waitingAfter = time.Minute

// Waiting is the reviewer's oldest step that has run for over a minute,
// and for how long, while the review runs: what the reviewer waits on.
func (r *Review) Waiting(now time.Time) (Item, time.Duration, bool) {
	if r == nil || !r.Running {
		return Item{}, 0, false
	}
	for _, it := range r.Steps {
		if it.Tool == ToolRunning && !it.Started.IsZero() && now.Sub(it.Started) >= waitingAfter {
			return it, now.Sub(it.Started), true
		}
	}

	return Item{}, 0, false
}

// WaitingOn says what the reviewer waits on, as "waiting on: pnpm install
// (12m)", or "" when no step has run for a minute.
func (r *Review) WaitingOn(now time.Time) string {
	it, d, ok := r.Waiting(now)
	if !ok {
		return ""
	}
	text := it.Label
	if it.Parts != nil {
		var b strings.Builder
		for _, p := range it.Parts {
			b.WriteString(p.Text)
		}
		text = b.String()
	}
	text = strings.Join(strings.Fields(text), " ")
	if r := []rune(text); len(r) > waitingText {
		text = string(r[:waitingText-1]) + "…"
	}

	return fmt.Sprintf("waiting on: %s (%dm)", text, int(d.Minutes()))
}

// waitingText is how much of a step WaitingOn shows.
const waitingText = 40

// LimitNote says which limit stopped the review: "stopped at the time
// limit", or "" when none did.
func (r *Review) LimitNote() string {
	if r == nil || r.Limit == "" {
		return ""
	}

	return "stopped at the " + string(r.Limit) + " limit"
}

// updateReview changes a review's item in place; the item's Review is
// copied, so an earlier state keeps its own.
func (s *State) updateReview(id string, fn func(*Review)) {
	s.update("review:"+id, func(it *Item) {
		if it.Review == nil {
			return
		}
		r := *it.Review
		fn(&r)
		it.Review = &r
	})
}

// showDiff puts /diff's changes in the transcript, or says, in Codex's
// words, why there are none.
func (s *State) showDiff(e DiffShown) {
	switch {
	case errors.Is(e.Err, gitdiff.ErrNotRepo):
		s.notice(session.LevelWarning, "/diff — not inside a git repository")
	case e.Err != nil:
		s.notice(session.LevelError, fmt.Sprintf("Failed to compute diff: %v", e.Err))
	case len(e.Diff.Files) == 0 && e.Diff.MoreUntracked == 0:
		s.notice(session.LevelInfo, "No changes detected.")
	default:
		d := e.Diff
		s.put(Item{Kind: KindDiff, Key: s.nextKey("diff"), GitDiff: &d})
	}
}

// ReviewRunning reports whether a /review is running, which esc esc stops.
func (s State) ReviewRunning() bool { return s.Reviewing != "" }

// reviewNote reads the message that handed a review to the main agent as
// a line of the transcript, since the user did not write it.
func reviewNote(text string) (string, bool) {
	if !codereview.IsExitMessage(text) {
		return "", false
	}

	return "the review went to the main agent with this message", true
}
