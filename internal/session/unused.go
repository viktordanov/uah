package session

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/viktordanov/uah-core/run/harness"

	"github.com/viktordanov/uah/internal/sessionfile"
)

// sidecarSuffix names a session's sidecar in the sessions directory.
const sidecarSuffix = ".uah.json"

// Unused lists the sessions in stateDir that infos does not have, which
// have no run: a sidecar with no item in the session file, such as a
// launch that was stopped before its first message, and a session file
// with history but no run record, such as one another program converted
// from another harness, with or without a sidecar. infos are the sessions
// with runs (Sessions, or the index). A never-used session's Info comes
// from its sidecar alone: no runs, no first prompt, last_sequence 0, and
// its creation time as both Started and LastActivity. A session with
// history adds its session file's: the header's creation time when no
// sidecar has one, its first message when no sidecar does, and its last
// item's Sequence and time. Resuming either under its ID continues it.
func Unused(stateDir string, infos []Info) ([]Info, error) {
	return unusedSessions(stateDir, infos, "", false)
}

func unusedSessions(stateDir string, infos []Info, prefix string, picker bool) ([]Info, error) {
	sessionsDir := filepath.Join(stateDir, "sessions")
	ids, err := unusedIDs(sessionsDir, infos, prefix)
	if err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return nil, nil
	}
	out := make([]Info, len(ids))
	readListings(len(ids), listingReaders, func(i int) {
		out[i] = unused(sessionsDir, ids[i], picker)
	})

	return slices.DeleteFunc(out, func(in Info) bool { return in.ID == "" }), nil
}

func unusedIDs(sessionsDir string, infos []Info, prefix string) ([]string, error) {
	entries, err := os.ReadDir(sessionsDir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to list sessions: %w", err)
	}
	known := make(map[string]bool, len(infos))
	for _, in := range infos {
		known[in.ID] = true
	}
	var ids []string
	for _, e := range entries {
		id, ok := strings.CutSuffix(e.Name(), sidecarSuffix)
		if !ok {
			id, ok = strings.CutSuffix(e.Name(), sessionFileSuffix)
		}
		if !ok || e.IsDir() || !strings.HasPrefix(id, prefix) || known[id] {
			continue
		}
		known[id] = true // a session's sidecar and file list it once
		ids = append(ids, id)
	}

	return ids, nil
}

// sessionFileSuffix names the runner's session file in the sessions
// directory.
const sessionFileSuffix = ".session.jsonl"

// unused is a session's Info from its sidecar and session file, when it
// has either; a session file that does not read is left out.
func unused(sessionsDir, id string, picker bool) Info {
	sc, found, err := ReadSidecar(sessionsDir, id)
	if err != nil {
		return Info{}
	}
	// A hidden child may have a large inherited history but no run of its own.
	if picker && (sc.Source == SourceSubagent || !found && strings.HasPrefix(id, SubagentIDPrefix)) {
		return Info{}
	}
	path := filepath.Join(sessionsDir, id+sessionFileSuffix)
	last, history, err := sessionfile.Last(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return Info{}
	}
	if !found && !history {
		return Info{}
	}
	in := Info{ID: id}
	if found {
		in.Workspace, in.FirstPrompt, in.Started, in.LastActivity = sc.Workspace, sc.FirstPrompt, sc.Created, sc.Created
		in.ApplySidecar(sc)
	} else if strings.HasPrefix(id, SubagentIDPrefix) {
		in.Source = SourceSubagent // a subagent without its sidecar stays out of the picker
	}
	if !history {
		return in
	}
	if in.Started.IsZero() || in.FirstPrompt == "" {
		h, first := firstMessage(path)
		if in.Started.IsZero() {
			in.Started = h.CreatedAt
		}
		in.FirstPrompt = cmp.Or(in.FirstPrompt, cutPrompt(first))
	}
	in.LastSequence = last.Sequence
	if !in.Held || last.RecordedAt.After(in.LastActivity) {
		in.LastActivity = last.RecordedAt // held messages kept since are later (saveHeld)
	}

	return in
}

// firstMessagePages is how many items firstMessage reads at most: the
// first message follows the header and a few developer messages.
const firstMessagePages = 64

// firstMessage is the session file's header and its first external
// input's text ("" when none is among its first items).
func firstMessage(path string) (sessionfile.Header, string) {
	h, page, err := sessionfile.Read(path, sessionfile.BeforeFirst, firstMessagePages)
	if err != nil {
		return h, ""
	}
	for _, it := range page.Items {
		var input sessionfile.Input
		if it.Kind != sessionfile.KindInput || it.Decode(&input) != nil || input.Kind != sessionfile.InputExternal {
			continue
		}
		if text, err := input.Text(); err == nil {
			return h, text
		}
	}

	return h, ""
}

// WithUnused adds the sessions with no run (Unused) to infos, most
// recently active first.
func WithUnused(stateDir string, infos []Info) ([]Info, error) {
	return WithUnusedPrefix(stateDir, infos, "")
}

// WithUnusedPrefix supplements a prefix lookup without reading unrelated
// sidecars and transcripts. Only names from the directory become paths.
func WithUnusedPrefix(stateDir string, infos []Info, prefix string) ([]Info, error) {
	unused, err := unusedSessions(stateDir, infos, prefix, false)

	return addSessions(infos, unused), err
}

// WithHistory adds the sessions with history but no run to infos, most
// recently active first: the ones the resume picker and --last offer,
// which leave out a session that never ran, as there is nothing in it to
// go back to. A session that holds messages for its next run, such as
// `uah review`'s with the findings, has history.
func WithHistory(stateDir string, infos []Info) ([]Info, error) {
	return withHistory(stateDir, infos, false)
}

// PickerSessions returns the interactive sessions and saved reviews.
func PickerSessions(stateDir string, infos []Info) ([]Info, error) {
	all, err := withHistory(stateDir, infos, true)
	return Interactive(all), err
}

func withHistory(stateDir string, infos []Info, picker bool) ([]Info, error) {
	unused, err := unusedSessions(stateDir, infos, "", picker)
	if err != nil {
		return infos, err
	}
	unused = slices.DeleteFunc(unused, func(in Info) bool { return !in.hasHistory() })

	return addSessions(infos, unused), nil
}

// A session with no run can still contain a transcript or a pending review.
func (in Info) hasHistory() bool { return in.LastSequence != 0 || in.Held }

func addSessions(infos, extra []Info) []Info {
	if len(extra) == 0 {
		return infos
	}
	infos = append(slices.Clone(infos), extra...)
	slices.SortStableFunc(infos, func(a, b Info) int { return b.LastActivity.Compare(a.LastActivity) })

	return infos
}

// Used reports whether the session has history: a run, an item in its
// session file, or messages held for its next run. A session without any
// never ran, so starting it under its ID loses nothing.
func Used(stateDir, id string) (bool, error) {
	sessionsDir := filepath.Join(stateDir, "sessions")
	has, err := hasItems(sessionsDir, id)
	if err != nil || has {
		return has, err
	}
	sc, _, err := ReadSidecar(sessionsDir, id)
	if err != nil || len(sc.Held) > 0 {
		return err == nil, err // an unreadable sidecar may hold a review's findings
	}
	records, err := harness.New(harness.Config{StateDir: stateDir}).Runs()
	if err != nil {
		return false, fmt.Errorf("failed to list runs: %w", err)
	}

	return slices.ContainsFunc(records, func(r harness.RunRecord) bool { return r.Result.Request.SessionID == id }), nil
}

// hasItems reports whether the session file has an item; a missing file
// has none.
func hasItems(sessionsDir, id string) (bool, error) {
	_, found, err := sessionfile.Last(filepath.Join(sessionsDir, id+sessionFileSuffix))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}

	return found, err
}
