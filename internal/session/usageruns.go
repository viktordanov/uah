package session

import (
	"context"
	json "encoding/json/v2"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/viktordanov/uah-core/run/core"
	"github.com/viktordanov/uah-core/run/harness"
	"github.com/viktordanov/uah-core/run/stream"
)

func (p *usagePruner) events(ctx context.Context) error {
	runs, err := openPrivateDir(p.root, "runs")
	if errors.Is(err, fs.ErrNotExist) {
		return ctx.Err()
	}
	if err != nil {
		return err
	}
	defer runs.Close()
	names, err := runs.Readdirnames(-1)
	if err != nil {
		return err
	}
	slices.Sort(names)
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !diskSessionID(name) {
			continue
		}
		if err := p.eventLog(ctx, runs, name); err != nil {
			return err
		}
	}

	return ctx.Err()
}

// An events file has no session header. Bind it to a verified journal
// using both records of the run. Never guess from directory names.
func (p *usagePruner) eventLog(ctx context.Context, runs *os.File, name string) error {
	path := filepath.Join("runs", name, harness.EventsFile)
	dir, err := openPrivateDir(runs, name)
	if err != nil {
		p.skip(path, "unsafe run directory")

		return nil
	}
	defer dir.Close()
	run := usageRun{name: name}
	var summary, request usageMetadata
	run.summary, err = readUsageMetadata(dir, harness.SummaryFile, &summary)
	if err != nil || !summary.complete(name) {
		p.skip(path, "unverified or unfinished run")

		return nil
	}
	run.request, err = readUsageMetadata(dir, harness.RequestFile, &request)
	if err != nil || request.Session != summary.Session || request.Run != "" && request.Run != name {
		p.skip(path, "unverified run request")

		return nil
	}
	if _, ok := p.verified[summary.Session]; !ok {
		p.skip(path, "session history skipped or missing")

		return nil
	}

	return p.process(ctx, dir, harness.EventsFile, summary.Session, &run)
}

type usageMetadata struct {
	Version int         `json:"v"`
	Session string      `json:"session_id"`
	Run     string      `json:"run_id"`
	Status  core.Status `json:"status"`
}

func (m usageMetadata) complete(name string) bool {
	switch m.Status {
	case core.StatusOK, core.StatusFailed, core.StatusTimeout, core.StatusInterrupted, core.StatusDiskLimit:
		return m.Version == stream.SchemaVersion && m.Run == name && diskSessionID(m.Session)
	default:
		return false
	}
}

func readUsageMetadata(dir *os.File, name string, meta *usageMetadata) (diskStamp, error) {
	src, err := openDiskChild(dir, name, false)
	if err != nil {
		return diskStamp{}, err
	}
	defer src.Close()
	s, err := stampOf(src)
	if err != nil || s.size > diskRecordLimit {
		return diskStamp{}, errUsageRecord
	}
	if info, err := src.Stat(); err != nil || !privateFile(info) {
		return diskStamp{}, errDiskReplacement
	}
	if err := json.UnmarshalRead(io.NewSectionReader(src, 0, s.size), meta, json.MatchCaseInsensitiveNames(true)); err != nil {
		return diskStamp{}, errUsageRecord
	}

	return s, nil
}

type usageRun struct {
	name             string
	summary, request diskStamp
}

func (r *usageRun) current(root, dir *os.File) bool {
	runs, err := openPrivateDir(root, "runs")
	if err != nil {
		return false
	}
	defer runs.Close()
	current, err := childStamp(runs, r.name)
	if err != nil {
		return false
	}
	actual, err := stampOf(dir)

	return err == nil && actual == current && sameUsageFile(dir, harness.SummaryFile, r.summary) && sameUsageFile(dir, harness.RequestFile, r.request)
}
