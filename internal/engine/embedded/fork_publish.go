package embedded

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/viktordanov/uah-core/harness/session"
	"github.com/viktordanov/uah-core/harness/sessionstore/localfile"

	"github.com/viktordanov/uah/internal/compaction"
	uahsession "github.com/viktordanov/uah/internal/session"
)

// A projected child is unusable without its rebased compaction. Build
// everything privately and expose the session only after its sidecars.
func createFork(ctx context.Context, history forkHistory, dir, parentID, childID string) error {
	stage, err := os.MkdirTemp(dir, ".fork-")
	if err != nil {
		return fmt.Errorf("failed to stage the fork: %w", err)
	}
	defer os.RemoveAll(stage)
	if err := writeFork(ctx, history, dir, parentID, stage, childID); err != nil {
		return err
	}

	return publishFork(stage, dir, childID)
}

func writeFork(ctx context.Context, history forkHistory, dir, parentID, stage, childID string) error {
	store, err := localfile.New(stage)
	if err != nil {
		return fmt.Errorf("failed to open the fork store: %w", err)
	}
	if _, err := store.Create(ctx, session.ID(childID)); err != nil {
		return fmt.Errorf("failed to create session %q: %w", childID, err)
	}
	if err := replay(filepath.Join(stage, childID+".session.jsonl"), history.items); err != nil {
		return err
	}
	if history.summary != nil {
		err = compaction.OpenLog(stage, childID).Append(*history.summary)
	} else {
		err = copyCompactions(dir, parentID, stage, childID, history.at)
	}
	if err != nil {
		return err
	}
	if err := copyUpdatesRejected(dir, parentID, stage, childID); err != nil {
		return err
	}
	if err := copySearches(dir, parentID, stage, childID); err != nil {
		return err
	}
	if temp := uahsession.TempDir(dir, parentID); namesPath(history.items, temp) {
		if err := writeForkMetadata(forkTempPath(stage, childID), []byte(temp)); err != nil {
			return fmt.Errorf("failed to note the fork's $TMPDIR: %w", err)
		}
	}

	return nil
}

// The fork's auxiliary files are created once, inside its private stage.
// Sync each file on its original descriptor before publishing any names.
// Replay and compaction already sync their own writes.
func writeForkMetadata(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}

	return writeSyncClose(f, data)
}

func writeSyncClose(f *os.File, data []byte) error {
	_, err := f.Write(data)
	if err == nil {
		err = f.Sync()
	}

	return errors.Join(err, f.Close())
}

// A link creates each name exclusively. Keep the staging
// names until publication succeeds so rollback can check file identity.
func publishFork(stage, dir, childID string) error {
	sessionName := childID + ".session.jsonl"
	if _, err := os.Lstat(filepath.Join(dir, sessionName)); err == nil {
		return fmt.Errorf("cannot publish session %q: %w", childID, fs.ErrExist)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	entries, err := os.ReadDir(stage)
	if err != nil {
		return err
	}
	var names []string
	for _, entry := range entries {
		if entry.Name() != sessionName {
			names = append(names, entry.Name())
		}
	}
	parent, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer parent.Close()
	names = append(names, sessionName)
	for i, name := range names {
		if name == sessionName && i > 0 {
			if err := parent.Sync(); err != nil {
				return errors.Join(err, rollbackFork(stage, dir, names[:i]))
			}
		}
		if err := os.Link(filepath.Join(stage, name), filepath.Join(dir, name)); err != nil {
			return errors.Join(fmt.Errorf("failed to publish the fork: %w", err), rollbackFork(stage, dir, names[:i]))
		}
	}

	if err := parent.Sync(); err != nil {
		return errors.Join(err, rollbackFork(stage, dir, names))
	}

	return nil
}

func rollbackFork(stage, dir string, names []string) error {
	var failures []error
	for _, name := range slices.Backward(names) {
		path := filepath.Join(dir, name)
		source, err := os.Lstat(filepath.Join(stage, name))
		if err != nil {
			failures = append(failures, err)
			continue
		}
		target, err := os.Lstat(path)
		if err == nil && os.SameFile(source, target) {
			err = os.Remove(path)
		}
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			failures = append(failures, err)
		}
	}

	return errors.Join(failures...)
}
