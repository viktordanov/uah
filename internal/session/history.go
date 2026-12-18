package session

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/viktordanov/uah-core/run/core"
	"github.com/viktordanov/uah-core/run/harness"
	"github.com/viktordanov/uah-core/run/stream"

	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/images"
	"github.com/viktordanov/uah/internal/toolpolicy"
)

// Info summarizes one session from its run records.
type Info struct {
	ID          string
	FirstPrompt string
	// Name is the user's name for the session (/rename), from its sidecar
	// ("" when it has none); Title shows it instead of FirstPrompt.
	Name         string
	Provider     string
	Model        string
	Effort       string
	Workspace    string
	Runs         int
	Started      time.Time
	LastActivity time.Time
	Status       core.Status // of the newest run; "running" while one is in progress
	Tokens       core.Tokens
	// Source is where the session started (including SourceReview), or ""
	// when it has no sidecar.
	Source string
	// Parent is the spawning session of a subagent.
	Parent string
	// Fast and Mode are the fast mode and the permission mode the session
	// last used, from its sidecar (nil and "" when it does not record them).
	Fast        *bool
	ServiceTier string
	Mode        approval.Mode
	// AdaptiveEffort is the adaptive effort the session last used, from
	// its sidecar ("" when it does not record it).
	AdaptiveEffort string
	// Saved reports whether the sidecar recorded the settings, which then
	// replaced the provider, model, and effort of the newest run.
	Saved bool
	// Tools is the tool policy the session last ran under, from its
	// sidecar (nil: none).
	Tools *toolpolicy.Policy
	// LastSequence is the sidecar's last_sequence: the Sequence of the
	// session file's last item when the last turn ended (0: unknown).
	LastSequence uint64
	// Held reports whether the sidecar keeps messages for the next run,
	// such as a /review's findings: history, though the session never ran.
	Held bool
}

// Title is how a listing names the session: its name, else its first
// message.
func (in Info) Title() string { return cmp.Or(in.Name, in.FirstPrompt) }

// LoadedRun is one run of a session with its decoded runner events.
type LoadedRun struct {
	Record harness.RunRecord
	Events []core.Event
}

// Sessions lists sessions in stateDir, most recently active first. It reads
// only summaries and requests, never full event files.
func Sessions(stateDir string) ([]Info, error) {
	records, err := harness.New(harness.Config{StateDir: stateDir}).Runs()
	if err != nil {
		return nil, fmt.Errorf("failed to list sessions: %w", err)
	}
	bySession := map[string][]harness.RunRecord{}
	for _, r := range records {
		id := r.Result.Request.SessionID
		bySession[id] = append(bySession[id], r)
	}
	infos := make([]Info, 0, len(bySession))
	for id, runs := range bySession {
		infos = append(infos, summarize(id, runs))
	}
	ApplySidecars(filepath.Join(stateDir, "sessions"), infos)
	slices.SortFunc(infos, ByActivity)

	return infos, nil
}

// ByActivity orders every session listing: most recently active first,
// then the lowest session ID. The run index and the file fallback must
// agree, because the first row is the session --last selects.
func ByActivity(a, b Info) int {
	return cmp.Or(b.LastActivity.Compare(a.LastActivity), strings.Compare(a.ID, b.ID))
}

// summarize folds a session's runs (newest first) into an Info.
func summarize(id string, runs []harness.RunRecord) Info {
	newest, oldest := runs[0].Result, runs[len(runs)-1]
	info := Info{
		ID: id, Runs: len(runs), Started: oldest.Result.StartedAt,
		Provider: newest.Request.Provider, Model: newest.Request.Model, Effort: newest.Request.Effort,
		Workspace: newest.Request.Workspace, Status: newest.Status,
	}
	for _, r := range runs {
		info.Tokens = info.Tokens.Add(runTokens(r.Dir))
		end := r.Result.StartedAt.Add(r.Result.Wall)
		if end.After(info.LastActivity) {
			info.LastActivity = end
		}
	}
	if req, err := harness.LoadRequest(oldest.Dir); err == nil {
		info.FirstPrompt = firstPrompt(req)
	}

	return info
}

// runTokens are the tokens a run used, from its summary.json.
func runTokens(dir string) core.Tokens {
	b, err := os.ReadFile(filepath.Join(dir, harness.SummaryFile))
	if err != nil {
		return core.Tokens{}
	}
	var d stream.SummaryDTO
	if json.Unmarshal(b, &d) != nil {
		return core.Tokens{}
	}

	return SummaryTokens(d)
}

// loadRecord reads a run's summary.json as harness.Runs does, with the
// statistics it leaves out.
func loadRecord(dir string) (harness.RunRecord, bool) {
	b, err := os.ReadFile(filepath.Join(dir, harness.SummaryFile))
	if err != nil {
		return harness.RunRecord{}, false
	}
	var d stream.SummaryDTO
	if json.Unmarshal(b, &d) != nil {
		return harness.RunRecord{}, false
	}
	res := stream.SummaryFromDTO(d)
	res.Stats = SummaryStats(d)

	return harness.RunRecord{Dir: dir, Result: res, Complete: res.Status != core.StatusRunning}, true
}

// SummaryStats restores the fields used for session totals from the
// saved summary, including for runs whose events are still deferred.
func SummaryStats(d stream.SummaryDTO) core.Stats {
	s := d.Stats

	return core.Stats{
		Turns: s.Turns, ToolCalls: s.ToolCalls, MaxParallelTools: s.MaxParallelTools,
		ToolModelOverlap: time.Duration(s.ToolModelOverlapMS) * time.Millisecond,
		ToolBusyTime:     time.Duration(s.ToolBusyMS) * time.Millisecond, Tokens: SummaryTokens(d),
	}
}

// SummaryTokens are the tokens of a run summary. The harness's run records
// carry none: uagent v0.7.0's stream.SummaryFromDTO reads only the
// summary's metadata, not its stats.
func SummaryTokens(d stream.SummaryDTO) core.Tokens {
	t := d.Stats.Tokens

	return core.Tokens{
		InputTokens: t.Input, CachedInputTokens: t.CachedInput, CacheWriteInputTokens: t.CacheWriteInput,
		OutputTokens: t.Output, ReasoningTokens: t.Reasoning,
	}
}

func firstPrompt(req core.Request) string {
	if req.Prompt != "" {
		return req.Prompt
	}
	texts := make([]string, 0, len(req.Messages))
	for _, m := range req.Messages {
		texts = append(texts, images.Display(m.Text)) // pasted images show as their placeholders
	}

	return strings.Join(texts, "\n")
}

// Load reads every run of a session in start order, with its events. The
// runner writes only the items each run appended, so the runs together are
// the whole transcript, after any history another program wrote before
// the first run (withPrior). Saved compactions join the events they happened
// among, as engine.Compacted, applied patches their calls, as
// engine.PatchApplied, failed commands and MCP calls their output, as
// engine.ToolOutput, and rewinds the run before them, as engine.Rewound.
// Each run's result carries its tokens, from its summary.
//
// Load finds the session's runs by reading every run summary in stateDir;
// store.Load finds them in the index and calls LoadRuns.
func Load(stateDir, id string) ([]LoadedRun, error) {
	return LoadContext(context.Background(), stateDir, id)
}

// LoadContext is Load with cancellation between runs.
func LoadContext(ctx context.Context, stateDir, id string) ([]LoadedRun, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	records, err := harness.New(harness.Config{StateDir: stateDir}).Runs()
	if err != nil {
		return nil, fmt.Errorf("failed to load session: %w", err)
	}
	var dirs []string
	for _, r := range slices.Backward(records) {
		if r.Result.Request.SessionID == id {
			dirs = append(dirs, r.Dir)
		}
	}

	return LoadRunsContext(ctx, stateDir, id, dirs)
}

// LoadRuns is Load of the session's run directories, in start order. A
// directory without a readable summary of the session is left out, as
// Load's scan leaves it out.
func LoadRuns(stateDir, id string, dirs []string) ([]LoadedRun, error) {
	return LoadRunsContext(context.Background(), stateDir, id, dirs)
}

// LoadRunsContext checks for cancellation between runs and replayed records.
func LoadRunsContext(ctx context.Context, stateDir, id string, dirs []string) ([]LoadedRun, error) {
	br := bufio.NewReaderSize(nil, replayBufferSize)
	runs, err := readRuns(ctx, br, id, dirs, nil)
	if err != nil {
		return nil, err
	}
	runs = withPrior(ctx, br, stateDir, id, runs)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	runs, err = withCompactions(stateDir, id, runs)
	if err != nil {
		return nil, err
	}

	return withRewinds(stateDir, id, runs)
}

func readRuns(ctx context.Context, br *bufio.Reader, id string, dirs []string, next *harness.RunRecord) ([]LoadedRun, error) {
	var runs []LoadedRun
	for _, dir := range dirs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		r, ok := loadRecord(dir)
		if next != nil && next.Dir == dir {
			// A partial rewrite can use the reserved summary. A directory
			// now identifying a different run cannot supply its events.
			if !ok {
				r = *next
			} else if r.Result.Request.SessionID != id || r.Result.Request.RunID != next.Result.Request.RunID {
				return nil, fmt.Errorf("saved run %s changed during replay", next.Result.Request.RunID)
			}
		} else if !ok || r.Result.Request.SessionID != id {
			continue
		}
		events, err := loadEvents(ctx, br, r.Dir)
		if err != nil {
			return nil, fmt.Errorf("failed to load run %s: %w", r.Result.Request.RunID, err)
		}
		runs = append(runs, LoadedRun{Record: r, Events: events})
	}

	return runs, nil
}

// InDir keeps the sessions whose workspace is dir.
func InDir(infos []Info, dir string) []Info {
	want := normalizeDir(dir)
	// Resolve symlinks once per distinct workspace within this listing.
	matches := make(map[string]bool)
	var out []Info
	for _, in := range infos {
		match, known := matches[in.Workspace]
		if !known {
			match = in.Workspace != "" && normalizeDir(in.Workspace) == want
			matches[in.Workspace] = match
		}
		if match {
			out = append(out, in)
		}
	}

	return out
}

// ActiveSince keeps the sessions with activity after t.
func ActiveSince(infos []Info, t time.Time) []Info {
	var out []Info
	for _, in := range infos {
		if in.LastActivity.After(t) {
			out = append(out, in)
		}
	}

	return out
}

// NormalDir is a directory as InDir compares it: absolute, with its
// symbolic links resolved.
func NormalDir(p string) string { return normalizeDir(p) }

// normalizeDir makes p absolute and clean and resolves symlinks, the way
// Codex matches a session's working directory.
func normalizeDir(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		abs = p
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		abs = resolved
	}

	return filepath.Clean(abs)
}
