package embedded

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/viktordanov/uah-core/harness/session"
	"github.com/viktordanov/uah-core/harness/sessionstore/localfile"

	"github.com/viktordanov/uah/internal/compaction"
	uahsession "github.com/viktordanov/uah/internal/session"
)

// A projected child is unusable without its rebased compaction. Build
// everything privately and expose the session only after its sidecars.
func createFork(ctx context.Context, history forkHistory, dir, parentID, childID string) (err error) {
	if !forkID.MatchString(childID) {
		return fmt.Errorf("invalid child session ID %q", childID)
	}
	slot, err := lockFork(ctx, dir)
	if err != nil {
		return fmt.Errorf("failed to lock the fork stage: %w", err)
	}
	defer slot.Close()
	if err := recoverFork(slot, dir); err != nil {
		return fmt.Errorf("recover interrupted fork: %w", err)
	}
	stage := slot.Name()
	defer func() {
		if cleanup := recoverFork(slot, dir); cleanup != nil {
			err = errors.Join(err, cleanup)
		} else if checkForkSlot(slot) == nil {
			_ = os.Remove(stage)
		}
	}()
	if err := writeForkMetadata(filepath.Join(stage, forkMarker+childID), nil); err != nil {
		return err
	}
	// Give even an interrupted localfile.Create an ownership marker.
	if err := slot.Sync(); err != nil {
		return err
	}
	if err := writeFork(ctx, history, dir, parentID, stage, childID); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := checkForkSlot(slot); err != nil {
		return err
	}
	if err := slot.Sync(); err != nil {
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
	if err := replay(ctx, filepath.Join(stage, childID+".session.jsonl"), history.items); err != nil {
		return err
	}
	if err := history.reconcileCanceled(ctx); err != nil {
		return err
	}
	child := compaction.OpenLog(stage, childID)
	for _, rec := range history.records {
		if err := child.Append(rec); err != nil {
			return err
		}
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

// Even an auxiliary file absent from the new copy could change the
// child's requests. Refuse all previous names we cannot prove we own.
func forkLinks(stage, dir, id string) ([]string, error) {
	var names []string
	sessionName := id + ".session.jsonl"
	// A child does not copy rewinds or restore checkpoints. It must
	// never start with either file from a different session.
	files := append(forkMetadata(id), sessionName)
	for _, name := range append(files, id+".rewind.jsonl", id+".checkpoint.json") {
		if _, err := os.Lstat(filepath.Join(dir, name)); err == nil {
			return nil, fmt.Errorf("cannot publish session %q, %s: %w", id, name, fs.ErrExist)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
	}
	for _, name := range files {
		info, err := os.Lstat(filepath.Join(stage, name))
		if name != sessionName && errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() {
			return nil, errForkStage
		}
		if name != sessionName {
			names = append(names, name)
		}
	}

	return names, nil
}

// A link creates each name exclusively. Keep the staging
// names until publication succeeds so rollback can check file identity.
func publishFork(stage, dir, childID string) error {
	sessionName := childID + ".session.jsonl"
	names, err := forkLinks(stage, dir, childID)
	if err != nil {
		return err
	}
	parent, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer parent.Close()
	// The slot and its contents must be reachable after a crash before
	// publishing the first hard link outside it.
	if err := parent.Sync(); err != nil {
		return err
	}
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

// The session is published last, so retract it first. Stop on any
// failure. Recovery can retry cleanup, but a visible child must keep
// its summary even if its public name has been replaced.
func rollbackFork(stage, dir string, names []string) error {
	for _, name := range slices.Backward(names) {
		path := filepath.Join(dir, name)
		target, err := os.Lstat(path)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		source, err := os.Lstat(filepath.Join(stage, name))
		if err != nil {
			return err
		}
		if !os.SameFile(source, target) {
			if strings.HasSuffix(name, ".session.jsonl") {
				return fmt.Errorf("cannot retract replaced session %q: %w", name, fs.ErrExist)
			}
			continue
		}
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}

	return nil
}
