package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/viktordanov/uah/internal/home"
	"github.com/viktordanov/uah/internal/sandbox"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/internal/store"
)

// FindSession finds a session by exact ID or unique prefix.
func FindSession(ctx context.Context, stateDir, ref string) (session.Info, error) {
	infos, err := store.List(ctx, stateDir)
	if err == nil {
		infos, err = session.WithUnused(stateDir, infos) // a session that never ran resumes under its ID
	}
	if err != nil {
		return session.Info{}, err
	}
	var matches []session.Info
	for _, info := range infos {
		if info.ID == ref {
			return info, nil
		}
		if strings.HasPrefix(info.ID, ref) {
			matches = append(matches, info)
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

	return fmt.Errorf("%s. Session %s ran the review, and gets its findings when it answered; continue there: uah exec%s -s %s", msg, parent, stateDir, parent)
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
