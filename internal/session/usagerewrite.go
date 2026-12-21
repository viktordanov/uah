package session

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// Bound the work on a single record, not the size of the history.
// A partial or oversized record disqualifies the whole file.
const usageLineLimit = 32 << 20

type usageBuffers struct {
	reader *bufio.Reader
	writer *bufio.Writer
	long   []byte
}

func (b *usageBuffers) line(ctx context.Context) ([]byte, error) {
	b.long = b.long[:0]
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		part, err := b.reader.ReadSlice('\n')
		if len(b.long)+len(part) > usageLineLimit || errors.Is(err, io.EOF) {
			return nil, errUsageRecord
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			b.long = append(b.long, part...)
			continue
		}
		if len(b.long) == 0 {
			return part, err
		}
		b.long = append(b.long, part...)

		return b.long, err
	}
}

// A replacement is private, in the same directory and never published
// until every record and the session's ownership have been checked.
type usageFile struct {
	dir            *os.File
	name           string
	source, temp   *os.File
	before, staged diskStamp
	selected       int64
}

func (f *usageFile) close() {
	if f.temp != nil {
		name := filepath.Base(f.temp.Name())
		if stamp, err := stampOf(f.temp); err == nil && sameUsageFile(f.dir, name, stamp) {
			_ = unix.Unlinkat(int(f.dir.Fd()), name, 0)
		}
		_ = f.temp.Close()
	}
	if f.source != nil {
		_ = f.source.Close()
	}
}

func sameUsageFile(dir *os.File, name string, want diskStamp) bool {
	got, err := childStamp(dir, name)

	return err == nil && got == want
}

func (f *usageFile) open() error {
	src, err := openDiskChild(f.dir, f.name, false)
	if err != nil {
		return err
	}
	f.source = src
	info, err := src.Stat()
	if err != nil || !privateFile(info) {
		return errDiskReplacement
	}
	f.before, err = stampOf(src)

	return err
}

func (f *usageFile) scan(ctx context.Context, b *usageBuffers, journal usageJournal, write bool) error {
	if f.before.size == 0 && journal.id != "" {
		return errUsageRecord
	}
	if err := f.checkStage(ctx, b, journal, write); err != nil {
		return err
	}
	b.reader.Reset(io.NewSectionReader(f.source, 0, f.before.size))
	for pos := int64(0); pos < f.before.size; {
		line, err := b.line(ctx)
		if err != nil {
			return err
		}
		cut, err := journal.cut(line)
		if err != nil {
			return err
		}
		f.selected += int64(cut.end - cut.start)
		if write && f.selected > 0 {
			if f.temp == nil {
				if err := f.start(ctx, b.writer, pos); err != nil {
					return err
				}
			}
			if _, err := b.writer.Write(line[:cut.start]); err != nil {
				return err
			}
			if _, err := b.writer.Write(line[cut.end:]); err != nil {
				return err
			}
		}
		pos += int64(len(line))
	}
	if f.temp == nil {
		return nil
	}
	if err := b.writer.Flush(); err != nil {
		return err
	}
	// Reclaiming space must not make an old session look recently used.
	modified := unix.NsecToTimeval(f.before.modified.Nano())
	if err := unix.Futimes(int(f.temp.Fd()), []unix.Timeval{modified, modified}); err != nil {
		return err
	}

	if err := f.temp.Sync(); err != nil {
		return err
	}
	stamp, err := stampOf(f.temp)
	f.staged = stamp

	return err
}

// Create nothing for previews and histories with no per-item maps.
// Copy the verified, unchanged prefix once, in cancellable chunks.
func (f *usageFile) start(ctx context.Context, w *bufio.Writer, prefix int64) error {
	temp, err := createPrivateFile(f.dir, f.name+usageStageSuffix)
	if err != nil {
		return err
	}
	f.temp = temp
	w.Reset(temp)
	for prefix > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, err := io.CopyN(w, f.source, min(prefix, 1<<20))
		if err != nil {
			return err
		}
		prefix -= n
	}

	return nil
}

// The caller holds the session locks. A sync error after rename must
// still report the bytes reclaimed by this file.
func (f *usageFile) publish(ctx context.Context) (int64, error) {
	name := filepath.Base(f.temp.Name())
	if f.staged.size != f.before.size-f.selected || f.staged.links != 1 ||
		!sameUsageFile(f.dir, name, f.staged) || !sameUsageFile(f.dir, f.name, f.before) {
		return 0, errDiskReplacement
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	fd := int(f.dir.Fd())
	if err := unix.Renameat(fd, name, fd, f.name); err != nil {
		return 0, err
	}

	return f.selected, f.dir.Sync()
}
