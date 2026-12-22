package session

import (
	"slices"
	"time"

	"github.com/viktordanov/uah/internal/sandbox"
)

// evGrant is a directory the session's grants just made writable, from
// any of its runs or its subagents' runs (sandbox.Grants).
type evGrant struct{ grant sandbox.Grant }

// GrantRestore identifies one check in the saved list, in sidecar order.
type GrantRestore struct {
	Path  string
	Index int
}

// openGrants gives the session its grants: a subagent shares its parent's
// (shared non-nil), and a root session makes its own, which its sidecar
// keeps. A resumed root session gets back the grants of its sidecar that
// still hold (sandbox.Grants.Valid), with a notice for each kept or
// dropped one; Open holds room in Events for them (len(sc.Grants)).
func (s *Session) openGrants(shared *sandbox.Grants, workspace string, sc Sidecar) {
	if shared != nil {
		s.grants = shared

		return
	}
	s.ownGrants = true
	s.grants = sandbox.NewGrants(workspace, func(g sandbox.Grant) { s.post(evGrant{grant: g}) })
	var kept []sandbox.Grant
	for i, g := range sc.Grants {
		var restore *GrantRestore
		if g.Reason == sandbox.GrantWorktree {
			restore = &GrantRestore{Path: g.Path, Index: i}
		}
		if s.grants.Keep(g) {
			kept = append(kept, g)
			s.out <- Notice{At: time.Now(), Level: LevelInfo, Restore: restore, Message: grantLine(g) + ", kept from before the resume"}
		} else {
			s.out <- Notice{At: time.Now(), Level: LevelWarning, Restore: restore, Message: droppedLine(g)}
		}
	}
	if s.sessionsDir != "" && len(kept) != len(sc.Grants) {
		s.warnIf(updateSidecar(s.sessionsDir, s.id, func(c *Sidecar) bool {
			c.Grants = kept

			return true
		}))
	}
}

// onGrant shows a new grant and keeps a worktree grant in the sidecar,
// when the session owns its grants. An approved grant is not kept: a
// resume would not restore it (sandbox.Grants.Valid).
func (s *Session) onGrant(g sandbox.Grant) {
	if s.ownGrants && s.sessionsDir != "" && g.Reason == sandbox.GrantWorktree {
		s.warnIf(updateSidecar(s.sessionsDir, s.id, func(c *Sidecar) bool {
			if slices.Contains(c.Grants, g) {
				return false
			}
			c.Grants = append(c.Grants, g)

			return true
		}))
	}
	s.emit(Notice{At: time.Now(), Level: LevelInfo, Message: grantLine(g)})
}

// grantLine is the transcript's line for a grant.
func grantLine(g sandbox.Grant) string {
	return "writable for this session: " + g.Path + " (" + reasonText(g.Reason) + ")"
}

// droppedLine is the notice for a grant a resume did not keep.
func droppedLine(g sandbox.Grant) string {
	return "no longer writable for this session: " + g.Path + " is not a git worktree of this repository now"
}

func reasonText(r sandbox.GrantReason) string {
	switch r {
	case sandbox.GrantWorktree:
		return "a git worktree of this repository"
	case sandbox.GrantApproved:
		return "your approval"
	}

	return string(r)
}
