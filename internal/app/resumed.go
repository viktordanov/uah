package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/viktordanov/uah/internal/home"
	"github.com/viktordanov/uah/internal/sandbox"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/internal/store"
)

// identifySession resolves the session before selecting its workspace and
// configuration. A new named session must pass the existing-history check.
func identifySession(ctx context.Context, stateDir string, in Inputs, opts *session.Options) (session.Info, error) {
	var resumed session.Info
	var err error
	if in.SessionRef != "" {
		resumed, err = findResumed(ctx, stateDir, in.SessionRef, true)
		if err != nil {
			return session.Info{}, err
		}
		opts.ID, opts.Resumed, opts.FirstPrompt = resumed.ID, true, resumed.FirstPrompt
	}
	if in.NewSessionID != "" {
		opts.ID, err = newSessionID(stateDir, in)
	}

	return resumed, err
}

// FindSession finds a session by exact ID or unique prefix.
func FindSession(ctx context.Context, stateDir, ref string) (session.Info, error) {
	infos, err := store.ListPrefix(ctx, stateDir, ref)
	if err != nil {
		return session.Info{}, err
	}
	if len(infos) == 1 && infos[0].ID == ref {
		return infos[0], nil
	}
	// A session with no run can be an exact match or make a prefix ambiguous.
	matches, err := session.WithUnusedPrefix(stateDir, infos, ref)
	if err != nil {
		return session.Info{}, err
	}
	for _, info := range matches {
		if info.ID == ref {
			return info, nil
		}
	}
	switch len(matches) {
	case 0:
		return session.Info{}, usage(fmt.Errorf("no session matches %q (see uah sessions)", ref))
	case 1:
		return matches[0], nil
	}

	return session.Info{}, usage(fmt.Errorf("%q matches %d sessions; use more of the ID", ref, len(matches)))
}

// findResumed finds the session to resume, with the tool policy it ran
// under. To open it (Setup, not Inspect), a /review's reviewer is
// refused: it would resume with uah's own prompt and write tools, no
// longer a read-only reviewer, and its findings went to the session that
// ran the review.
func findResumed(ctx context.Context, stateDir, ref string, opening bool) (session.Info, error) {
	info, err := FindSession(ctx, stateDir, ref)
	if err != nil {
		return session.Info{}, err
	}
	sc, _, err := session.ReadSidecar(filepath.Join(stateDir, "sessions"), info.ID)
	if err != nil {
		// The session list skips a sidecar it cannot read, but a resume
		// must not: it would drop the policy and widen the session's tools.
		return session.Info{}, fmt.Errorf("cannot resume session %s: its sidecar, which keeps its tool policy, is unreadable: %w", info.ID, err)
	}
	if sc.Review && opening {
		return session.Info{}, usage(reviewerResumeError(info.ID, sc.Parent, stateDirFlag(stateDir)))
	}
	info.Tools = sc.Tools // a session without a sidecar ran under none

	return info, nil
}

// reviewerResumeError refuses to resume a /review's reviewer, and names
// the session to continue instead.
func reviewerResumeError(id, parent, stateDir string) error {
	msg := fmt.Sprintf("session %s is a /review's reviewer, which cannot be resumed: it would no longer be read-only", id)
	if parent == "" {
		return errors.New(msg)
	}

	return fmt.Errorf("%s. Session %s ran the review, and gets its findings when it answered; continue there: uah resume%s %s", msg, parent, stateDir, parent)
}

// stateDirFlag is " --state-dir <dir>" when stateDir is not the one a
// plain uah command in this environment uses, for a command to copy.
func stateDirFlag(stateDir string) string {
	def, err := filepath.Abs(cmp.Or(os.Getenv(home.EnvStateDir), home.Dir()))
	if err != nil || def == stateDir {
		return ""
	}

	return " --state-dir " + sandbox.Quote(stateDir)
}
