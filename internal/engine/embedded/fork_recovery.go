package embedded

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"
)

// A fork can leave several public names before publishing the child log.
// Keep their original inodes in one private, versioned directory. The
// next fork can recover it even if it is for a different child. Never
// scan session history or infer ownership from an old .fork-* name.
const (
	forkSlot   = ".uah-fork-v1"
	forkMarker = ".pending-"
)

var (
	forkTemp     = regexp.MustCompile(`^\.session-[0-9]+\.tmp$`)
	forkID       = regexp.MustCompile("^[A-Za-z0-9-]+$")
	errForkStage = errors.New("unrecognized fork staging data")
)

// Lock only the publication area, not the sessions directory or the
// parent. A crash releases the lock. A waiter may have opened a slot
// the previous holder has since removed, so check the name after locking.
func lockFork(ctx context.Context, dir string) (*os.File, error) {
	path := filepath.Join(dir, forkSlot)
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := os.Mkdir(path, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
			return nil, err
		}
		slot, err := tryForkLock(path)
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, fs.ErrNotExist) {
			return slot, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(5 * time.Millisecond):
		}
	}
}

func tryForkLock(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_DIRECTORY, 0)
	if err != nil {
		return nil, err
	}
	err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if err == nil {
		err = checkForkSlot(f)
	}
	if err != nil {
		_ = f.Close()
		return nil, err
	}

	return f, nil
}

func checkForkSlot(slot *os.File) error {
	info, err := slot.Stat()
	if err != nil {
		return err
	}
	current, err := os.Lstat(slot.Name())
	if err != nil {
		return err
	}
	if !os.SameFile(info, current) {
		return syscall.EWOULDBLOCK
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || int(st.Uid) != os.Geteuid() || info.Mode().Perm() != 0o700 {
		return errForkStage
	}

	return nil
}

// Remove public names only if the child has no session and each name
// still denotes the corresponding staged file. Persist that rollback
// before discarding the private copies. If interrupted during cleanup,
// the marker remains until all other private names have gone.
func recoverFork(slot *os.File, dir string) error {
	if err := checkForkSlot(slot); err != nil {
		return err
	}
	stage := slot.Name()
	entries, err := os.ReadDir(stage)
	if err != nil || len(entries) == 0 {
		return err
	}
	id, err := stagedChild(entries)
	if err != nil {
		return fmt.Errorf("%s: %w", stage, err)
	}
	if err := undoUnpublished(stage, dir, id, entries); err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.Name() != forkMarker+id {
			if err := os.Remove(filepath.Join(stage, entry.Name())); err != nil {
				return err
			}
		}
	}
	if err := slot.Sync(); err != nil {
		return err
	}

	if err := os.Remove(filepath.Join(stage, forkMarker+id)); err != nil {
		return err
	}
	// A retry can reuse this directory immediately. Keep the old marker
	// from reappearing next to its successor after a power failure.
	return slot.Sync()
}

func stagedChild(entries []os.DirEntry) (string, error) {
	var child string
	for _, entry := range entries {
		id, ok := strings.CutPrefix(entry.Name(), forkMarker)
		if !ok {
			continue
		}
		if child != "" || !forkID.MatchString(id) {
			return "", errForkStage
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() || info.Size() != 0 || info.Mode().Perm()&0o077 != 0 {
			return "", errForkStage
		}
		st, ok := info.Sys().(*syscall.Stat_t)
		if !ok || st.Nlink != 1 || int(st.Uid) != os.Geteuid() {
			return "", errForkStage
		}
		child = id
	}
	if child == "" {
		return "", errForkStage
	}
	for _, entry := range entries {
		name := entry.Name()
		if !entry.Type().IsRegular() || (name != forkMarker+child && name != child+".session.jsonl" && !forkSidecar(child, name) && !forkTemp.MatchString(name)) {
			return "", errForkStage
		}
	}

	return child, nil
}

func forkMetadata(id string) []string {
	return []string{id + ".compaction.jsonl", id + ".effortupdates.json", id + ".forktmp", id + ".websearch.jsonl"}
}

func forkSidecar(id, name string) bool {
	return slices.Contains(forkMetadata(id), name)
}

func undoUnpublished(stage, dir, id string, entries []os.DirEntry) error {
	_, err := os.Lstat(filepath.Join(dir, id+".session.jsonl"))
	if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	var links []string
	for _, entry := range entries {
		if forkSidecar(id, entry.Name()) {
			links = append(links, entry.Name())
		}
	}
	if len(links) == 0 {
		return nil
	}
	if err := rollbackFork(stage, dir, links); err != nil {
		return err
	}
	parent, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer parent.Close()

	return parent.Sync()
}
