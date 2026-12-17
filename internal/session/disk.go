package session

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/viktordanov/uah-core/run/harness"
)

// DiskReport counts regular files under sessions, runs, and images.
// Each session has its own row, including children. Shared also covers
// anything that cannot be attributed to a session.
type DiskReport struct {
	Sessions []SessionDisk `json:"sessions"`
	Shared   DiskBytes     `json:"shared"`
	Total    DiskBytes     `json:"total"`
	Skipped  int           `json:"skipped_links_and_special_files"`
}

// SessionDisk uses recorded activity, falling back to modification times
// for a session without timestamps (for instance, orphaned tool output).
type SessionDisk struct {
	diskActivity

	ID           string    `json:"id"`
	Parent       string    `json:"parent,omitempty"`
	LastActivity time.Time `json:"last_activity"`
	AgeSeconds   int64     `json:"age_seconds"`
	Bytes        DiskBytes `json:"bytes"`

	modified time.Time
	sidecar  time.Time
	created  time.Time
}

// DiskBytes are apparent sizes, not allocated blocks or a promise of
// reclaimable space. Legacy caches are identified only by their location.
type DiskBytes struct {
	Transcript int64 `json:"transcript"`
	Runs       int64 `json:"run_records"`
	Tools      int64 `json:"tool_logs"`
	Images     int64 `json:"images"`
	Managed    int64 `json:"managed_caches"`
	Legacy     int64 `json:"legacy_caches"`
	Scratch    int64 `json:"other_scratch"`
	Other      int64 `json:"other"`
	Total      int64 `json:"total"`
}

func (b *DiskBytes) sum() {
	b.Total = b.Transcript + b.Runs + b.Tools + b.Images + b.Managed + b.Legacy + b.Scratch + b.Other
}

func (b *DiskBytes) add(row DiskBytes) {
	b.Transcript += row.Transcript
	b.Runs += row.Runs
	b.Tools += row.Tools
	b.Images += row.Images
	b.Managed += row.Managed
	b.Legacy += row.Legacy
	b.Scratch += row.Scratch
	b.Other += row.Other
	b.Total += row.Total
}

type diskScan struct {
	diskWalker

	rows   map[string]*SessionDisk
	images map[string]*diskImage
	shared DiskBytes
	tail   []byte // two blocks reused for transcript activity reads
}

// DiskUsage scans the state files only on request. It never opens the
// writable index or takes a session lock, which would create files.
func DiskUsage(ctx context.Context, stateDir string) (DiskReport, error) {
	scan := diskScan{
		rows:   make(map[string]*SessionDisk),
		images: make(map[string]*diskImage),
	}
	root, err := os.OpenFile(stateDir, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_DIRECTORY, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return scan.report(time.Now()), nil
	}
	if err != nil {
		return DiskReport{}, fmt.Errorf("failed to open state directory: %w", err)
	}
	defer root.Close()
	// Read image names before the references in queues and transcripts.
	for _, part := range []struct {
		name string
		read func(context.Context, diskFile) error
	}{
		{"images", scan.image},
		{"sessions", scan.session},
		{"runs", scan.run},
	} {
		err := scan.children(ctx, root, part.name, func(e diskFile) error { return part.read(ctx, e) })
		if err != nil {
			return DiskReport{}, fmt.Errorf("failed to measure %s: %w", part.name, err)
		}
	}

	return scan.report(time.Now()), nil
}

func (d *diskScan) report(now time.Time) DiskReport {
	for _, img := range d.images {
		if img.owner == nil || img.shared {
			d.shared.Images += img.size
		} else {
			img.owner.Bytes.Images += img.size
		}
	}
	d.shared.Other += d.sharedBytes
	d.shared.sum()
	out := DiskReport{
		Sessions: make([]SessionDisk, 0, len(d.rows)),
		Shared:   d.shared, Total: d.shared, Skipped: d.skipped,
	}
	for _, row := range d.rows {
		// Only a run or held input can supersede the transcript.
		// Importing can create a newer sidecar without user activity.
		if stamp := cmp.Or(row.recorded, row.sidecar); stamp.After(row.LastActivity) {
			row.LastActivity = stamp
		}
		row.LastActivity = cmp.Or(row.LastActivity, row.header, row.created, row.modified).UTC()
		row.AgeSeconds = max(0, int64(now.Sub(row.LastActivity)/time.Second))
		row.Bytes.sum()
		out.Sessions = append(out.Sessions, *row)
		out.Total.add(row.Bytes)
	}
	slices.SortFunc(out.Sessions, func(a, b SessionDisk) int {
		return cmp.Or(cmp.Compare(b.Bytes.Total, a.Bytes.Total), strings.Compare(a.ID, b.ID))
	})

	return out
}

// Imported histories can have IDs outside the runner's alphabet.
// Accept one printable filename component, never a path or a control.
func diskSessionID(id string) bool {
	return id != "" && id != "." && id != ".." && !strings.ContainsAny(id, "/\\") && utf8.ValidString(id) &&
		strings.TrimSpace(id) == id && strings.IndexFunc(id, func(r rune) bool { return !unicode.IsPrint(r) }) < 0
}

func (d *diskScan) row(id string, modified time.Time) *SessionDisk {
	r := d.rows[id]
	if r == nil {
		r = &SessionDisk{ID: id}
		d.rows[id] = r
	}
	if modified.After(r.modified) {
		r.modified = modified
	}

	return r
}

func (d *diskScan) session(ctx context.Context, e diskFile) error {
	if e.IsDir() && e.Name() == "operations" {
		return d.children(ctx, e.dir, e.Name(), func(op diskFile) error {
			return d.operations(ctx, e.dir, op)
		})
	}
	id, suffix := diskSessionFile(e.Name())
	if e.IsDir() || !diskSessionID(id) {
		return d.other(ctx, e)
	}
	row := d.row(id, e.ModTime())
	row.Bytes.Transcript += e.Size()
	switch suffix {
	case sidecarSuffix:
		var sc Sidecar
		if readDiskJSON(e.dir, e.Name(), &sc) {
			if diskSessionID(sc.Parent) {
				row.Parent = sc.Parent
			}
			row.sidecar, row.created = sc.LastActivity, sc.Created
			if len(sc.Held) > 0 {
				row.LastActivity = sc.LastActivity
			}
			for _, text := range sc.Queued {
				d.reference(row, text)
			}
		}
	case sessionFileSuffix:
		return d.transcript(ctx, row, e)
	}

	return nil
}

// Only remove the known suffix. An imported ID can itself contain dots.
func diskSessionFile(name string) (string, string) {
	for _, suffix := range sessionFiles {
		if id, ok := strings.CutSuffix(name, suffix); ok {
			return id, suffix
		}
	}
	if id, ok := strings.CutSuffix(name, ".lock"); ok {
		return id, ".lock"
	}

	return "", ""
}

func (d *diskScan) other(ctx context.Context, e diskFile) error {
	n, _, err := d.measure(ctx, e)
	d.shared.Other += n

	return err
}

func (d *diskScan) run(ctx context.Context, e diskFile) error {
	if !e.IsDir() {
		return d.other(ctx, e)
	}
	dir, err := openDiskChild(e.dir, e.Name(), true)
	if err != nil {
		return d.openError(err)
	}
	defer dir.Close()

	id, ended := diskRunSession(dir)
	n, modified, err := d.measureDir(ctx, dir, e.ModTime())
	if err != nil {
		return err
	}
	if id == "" {
		d.shared.Runs += n

		return nil
	}
	row := d.row(id, modified)
	row.Bytes.Runs += n
	if ended.After(row.LastActivity) {
		row.LastActivity = ended
	}

	return nil
}

// summary.json is rewritten while a run finishes. Its request still
// links the record to the session during an interrupted write.
func diskRunSession(dir *os.File) (string, time.Time) {
	var meta struct {
		SessionID string    `json:"session_id"`
		Started   time.Time `json:"started_at"`
		WallMS    int64     `json:"wall_ms"`
	}
	if readDiskJSON(dir, harness.SummaryFile, &meta) && diskSessionID(meta.SessionID) {
		if meta.Started.IsZero() {
			return meta.SessionID, time.Time{}
		}

		return meta.SessionID, meta.Started.Add(time.Duration(meta.WallMS) * time.Millisecond)
	}
	var req struct {
		SessionID string `json:"session_id"`
	}
	if readDiskJSON(dir, harness.RequestFile, &req) && diskSessionID(req.SessionID) {
		return req.SessionID, time.Time{}
	}

	return "", time.Time{}
}
