package session

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

// The store lock permits just one writer. Give its private copy a
// reserved name so a crash cannot leave anonymous transcript copies.
// Whole-session removal also knows the journal's staging suffix.
const usageStageSuffix = ".usage-prune"

var errUsageStage = errors.New("unverified usage staging file")

// Replace the journal suffix so even the longest imported ID fits.
// Run directories have one fixed events filename.
func usageStageName(log string) string {
	return strings.TrimSuffix(log, sessionFileSuffix) + usageStageSuffix
}

// Never adopt a file on its name alone. An interrupted write is a
// prefix of the exact output for this log. Compare it in bounded chunks
// before retrying, including partial records. A preview never unlinks.
func (f *usageFile) checkStage(ctx context.Context, b *usageBuffers, journal usageJournal, write bool) error {
	name := usageStageName(f.name)
	stage, err := openDiskChild(f.dir, name, false)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return errUsageStage
	}
	defer stage.Close()
	info, err := stage.Stat()
	if err != nil || !privateFile(info) || info.Mode() != 0o600 || info.Size() > f.before.size {
		return errUsageStage
	}
	before, err := stampOf(stage)
	if err != nil || !f.matchesStage(ctx, b, journal, stage, before.size) ||
		!sameUsageFile(f.dir, f.name, f.before) || !sameUsageFile(f.dir, name, before) {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errUsageStage
	}
	if !write {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	return unix.Unlinkat(int(f.dir.Fd()), name, 0)
}

func (f *usageFile) matchesStage(ctx context.Context, b *usageBuffers, journal usageJournal, stage *os.File, left int64) bool {
	b.reader.Reset(io.NewSectionReader(f.source, 0, f.before.size))
	buf := make([]byte, 64<<10)
	var matched bool
	for remaining := f.before.size; remaining > 0; {
		line, err := b.line(ctx)
		if err != nil {
			return false
		}
		cut, err := journal.cut(line)
		if err != nil {
			return false
		}
		remaining -= int64(len(line))
		matched = matched || cut.end > cut.start
		for _, part := range [][]byte{line[:cut.start], line[cut.end:]} {
			for len(part) > 0 && left > 0 {
				n := int(min(int64(len(part)), int64(len(buf)), left))
				if _, err := io.ReadFull(stage, buf[:n]); err != nil || !bytes.Equal(buf[:n], part[:n]) {
					return false
				}
				part = part[n:]
				left -= int64(n)
			}
		}
	}

	return matched && left == 0
}
