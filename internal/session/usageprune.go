package session

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// UsagePolicy targets closed sessions of any age unless OlderThan is set.
type UsagePolicy struct {
	OlderThan time.Duration
	Delete    bool
	// Confirmed limits an interactive cleanup to unchanged files in an
	// earlier preview. All eligibility and ownership checks still run.
	Confirmed *UsagePrune
}

// UsagePrune counts bytes in complete files. Logs lists candidates and
// skipped files, omitting verified histories with nothing to reclaim.
type UsagePrune struct {
	DryRun   bool                    `json:"dry_run"`
	Selected int64                   `json:"selected_bytes"`
	Removed  int64                   `json:"removed_bytes"`
	Logs     []UsageLog              `json:"logs"`
	checked  map[string]usagePreview // only in memory between preview and confirmation
}

// Both the file and its session must match the preview. A run can be
// reassigned through its metadata without touching events.jsonl.
type usagePreview struct {
	stamp diskStamp
	owner string
}

// UsageLog describes a file relative to the state directory.
type UsageLog struct {
	Path     string `json:"path"`
	Action   string `json:"action"`
	Reason   string `json:"reason,omitempty"`
	Selected int64  `json:"selected_bytes"`
	Removed  int64  `json:"removed_bytes"`
}

const usageChanged = "log, ownership or session activity changed during the scan"

type usagePruner struct {
	root, sessions *os.File
	index          cacheIndex
	cutoff         time.Time
	out            UsagePrune
	buf            usageBuffers
	verified       map[string]diskStamp
	confirmed      *UsagePrune
}

// PruneUsage removes just the raw per-item usage maps from closed journals
// and their finished run logs. It never opens the index or resumes a session.
// Each file commits independently. A later pass picks up after interruption.
func PruneUsage(ctx context.Context, stateDir string, policy UsagePolicy) (UsagePrune, error) {
	p := usagePruner{out: UsagePrune{DryRun: !policy.Delete, Logs: []UsageLog{}}, verified: make(map[string]diskStamp)}
	if policy.Delete {
		p.confirmed = policy.Confirmed
	} else {
		p.out.checked = make(map[string]usagePreview)
	}
	if stateDir == "" || policy.OlderThan < 0 {
		return p.out, errors.New("usage cleanup needs a state directory and a nonnegative age")
	}
	if policy.OlderThan > 0 {
		p.cutoff = time.Now().Add(-policy.OlderThan)
	}
	sessions, err := openPruneSessions(stateDir)
	if errors.Is(err, fs.ErrNotExist) {
		return p.out, ctx.Err()
	}
	if err != nil {
		return p.out, err
	}
	if err := lockCachePrune(sessions); err != nil {
		_ = sessions.Close()

		return p.out, err
	}
	defer closeLocked(sessions)
	p.sessions = sessions
	p.root, err = os.OpenFile(filepath.Dir(sessions.Name()), unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return p.out, err
	}
	defer p.root.Close()
	for _, dir := range []*os.File{p.root, sessions} {
		if info, err := dir.Stat(); err != nil || !privateFile(info) {
			return p.out, fmt.Errorf("unsafe usage directory: %s", dir.Name())
		}
	}
	var names []string
	p.index, names, err = cacheIndex{}.sessionFamilies(ctx, sessions)
	if err != nil {
		return p.out, err
	}
	p.buf = usageBuffers{reader: bufio.NewReaderSize(nil, 64<<10), writer: bufio.NewWriterSize(nil, 64<<10)}
	if err := p.histories(ctx, names); err != nil {
		return p.out, err
	}
	err = p.events(ctx)

	return p.out, err
}

func (p *usagePruner) histories(ctx context.Context, names []string) error {
	slices.Sort(names)
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return err
		}
		id, ok := strings.CutSuffix(name, sessionFileSuffix)
		if !ok || !diskSessionID(id) {
			continue
		}
		if err := p.process(ctx, p.sessions, name, id, nil); err != nil {
			return err
		}
	}

	return ctx.Err()
}

func (p *usagePruner) skip(path, reason string) {
	p.out.Logs = append(p.out.Logs, UsageLog{Path: path, Action: skipCache, Reason: reason})
}

func (p *usagePruner) process(ctx context.Context, dir *os.File, name, id string, run *usageRun) error {
	path := strings.TrimPrefix(filepath.Join(dir.Name(), name), p.root.Name()+string(os.PathSeparator))
	if p.confirmed != nil {
		if _, ok := p.confirmed.checked[path]; !ok {
			return nil
		}
	}
	f := usageFile{dir: dir, name: name}
	defer f.close()
	if err := f.open(); err != nil {
		p.skip(path, "missing or unsafe log")

		return nil
	}
	journal := usageJournal{id: id}
	owner := f.before
	if run != nil {
		journal.id = ""
		owner = p.verified[id]
	}
	locks, reason := p.index.lockFamilyWith(p.sessions, id, true)
	locks.close() // never block a resume while reading a long history
	switch {
	case p.confirmed != nil && p.confirmed.checked[path] != (usagePreview{f.before, id}):
		p.skip(path, "log changed since preview")
	case reason != "":
		p.skip(path, reason)
	case locks.guards[id+".lock"] == (diskStamp{}):
		p.skip(path, "missing session lock")
	case locks.guards[id+sessionFileSuffix] != owner:
		p.skip(path, "unverified session history")
	case !p.cutoff.IsZero() && (!locks.last.Before(p.cutoff) || !f.before.modTime().Before(p.cutoff)):
		p.skip(path, cacheTooRecent)
	default:
		if err := f.scan(ctx, &p.buf, journal, !p.out.DryRun); err != nil {
			if errors.Is(err, errUsageRecord) || errors.Is(err, errUsageStage) {
				p.skip(path, err.Error())

				return nil
			}

			return fmt.Errorf("scan %s: %w", path, err)
		}

		return p.finish(ctx, path, id, run, &f, &locks)
	}

	return nil
}

func (p *usagePruner) finish(ctx context.Context, path, id string, run *usageRun, f *usageFile, before *cacheLocks) error {
	// Even a no-op journal gates its event logs. Recheck it after the scan.
	if !sameUsageFile(f.dir, f.name, f.before) || !before.guardsCurrent(p.sessions) {
		p.skip(path, usageChanged)

		return ctx.Err()
	}
	if f.selected == 0 {
		if run == nil {
			p.verified[id] = f.before
			// A clean journal still gates its run logs.
			if p.out.DryRun {
				p.out.checked[path] = usagePreview{f.before, id}
			}
		}

		return ctx.Err()
	}
	locks, reason := p.index.lockFamilyWith(p.sessions, id, true)
	defer locks.close()
	if reason != "" || ctx.Err() != nil || !p.currentStore() || !before.guardsCurrent(p.sessions) || !locks.guardsCurrent(p.sessions) ||
		run != nil && !run.current(p.root, f.dir) {
		p.skip(path, usageChanged)

		return ctx.Err()
	}
	item := UsageLog{Path: path, Action: "would trim", Selected: f.selected}
	after := f.before
	var err error
	if p.out.DryRun {
		p.out.checked[path] = usagePreview{f.before, id}
	} else {
		item.Removed, err = f.publish(ctx)
		if errors.Is(err, errDiskReplacement) {
			p.skip(path, usageChanged)

			return nil
		}
		item.Action = "trimmed"
		if err == nil && run == nil {
			after, err = stampOf(f.temp)
		}
		if err != nil {
			item.Action = cacheInterrupted
		}
	}
	if run == nil && err == nil {
		p.verified[id] = after
	}
	p.out.Selected += item.Selected
	p.out.Removed += item.Removed
	p.out.Logs = append(p.out.Logs, item)

	return err
}

// Only the owner writes this log. Existing relatives are locked and a
// new UAH child also takes its parent's lease. Verify the store and the
// guarded names directly, without rescanning every unrelated sidecar
// and cache registration before each file replacement.
func (p *usagePruner) currentStore() bool {
	info, err := os.Lstat(p.root.Name())
	if err != nil || !info.IsDir() || !privateFile(info) {
		return false
	}
	root, err := p.root.Stat()
	if err != nil || !os.SameFile(info, root) {
		return false
	}
	dir, err := openPrivateDir(p.root, "sessions")
	if err != nil {
		return false
	}
	defer dir.Close()
	stamp, err := stampOf(dir)

	return err == nil && stamp.file == p.index.stamp.file
}
