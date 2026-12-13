package embedded

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"os"
	"syscall"

	"github.com/viktordanov/uah-core/harness/session"

	"github.com/viktordanov/uah/internal/compaction"
)

// open opens the file for the first write, after the head of its records
// and a record a crash left incomplete, which localfile's reader ignores.
func (l *logStore) open(ctx context.Context, id session.ID) error {
	switch {
	case id != l.id:
		return fmt.Errorf("session %q is not the run's %q: %w", id, l.id, fs.ErrInvalid)
	case l.err != nil:
		return l.err
	case l.closed:
		return errLogClosed
	case l.f != nil:
		return nil
	}
	head, items, err := l.openHistory(ctx)
	if err != nil {
		return err
	}
	f, size, err := openSessionLog(l.path, l.prefix)
	if err != nil {
		return fmt.Errorf("failed to open the session file: %w", err)
	}
	l.prefix = nil
	l.f, l.size, l.head, l.items = f, size, head, items
	l.syncMu.Lock()
	l.synced = size
	l.syncMu.Unlock()

	return nil
}

func openSessionLog(path string, prefix *restoredPrefix) (*os.File, int64, error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_APPEND|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, 0, err
	}
	size, err := committedSize(f, prefix)
	if err == nil && prefix == nil {
		err = f.Truncate(size)
	}
	if err != nil {
		_ = f.Close()

		return nil, 0, err
	}

	return f, size, nil
}

// committedSize is the size of the file up to its last line end. A
// validated checkpoint requires a complete tail, so never truncate on
// that path. Recheck the opened descriptor as well as its current name.
func committedSize(f *os.File, prefix *restoredPrefix) (int64, error) {
	st, err := f.Stat()
	if err != nil {
		return 0, err // the caller wraps it
	}
	if !st.Mode().IsRegular() {
		return 0, fs.ErrInvalid
	}
	if prefix != nil {
		if !prefix.Current(f.Name()) || !os.SameFile(st, prefix.File) || st.Size() != prefix.File.Size() || !st.ModTime().Equal(prefix.File.ModTime()) {
			return 0, compaction.ErrMismatch
		}

		return st.Size(), nil
	}
	buf := make([]byte, 4096)
	for end := st.Size(); end > 0; {
		start := max(0, end-int64(len(buf)))
		n, err := f.ReadAt(buf[:end-start], start)
		if err != nil {
			return 0, err
		}
		if i := bytes.LastIndexByte(buf[:n], '\n'); i >= 0 {
			return start + int64(i) + 1, nil
		}
		end = start
	}

	return 0, nil
}
