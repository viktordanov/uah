package evalrun

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/viktordanov/uah-core/harness/llm"

	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/engine/embedded"
	"github.com/viktordanov/uah/internal/llmcall"
)

// ProbeOptions are a probe run's places and tools.
type ProbeOptions struct {
	// Lab is the compaction lab: the session copies in sessions/, the runs
	// in probes/.
	Lab string
	// Bin is the uah binary the probes run.
	Bin      string
	Progress io.Writer
	// Stages, when set, are the only stages that run: prepare, references,
	// answers, judge.
	Stages []string
	// Getenv finds the provider's login (os.Getenv when nil).
	Getenv func(string) string
	// Models is uah's cached model list of the provider
	// (<home>/models/openai-codex.json). A run keeps a copy, made at its
	// first start, and gives it to every probe run ("": none).
	Models string
}

// The stages of a probe run, in order.
const (
	StagePrepare    = "prepare"
	StageReferences = "references"
	StageAnswers    = "answers"
	StageJudge      = "judge"
)

// probeProvider is the provider of every call of a probe run.
const probeProvider = "openai-codex"

// probeCacheKey is the prompt cache key of the run's direct calls.
const probeCacheKey = "uah-compaction-probe"

// ProbeDir is the run's folder in the lab.
func ProbeDir(lab string, plan Plan) string { return filepath.Join(lab, "probes", plan.Name) }

func (o ProbeOptions) sessions() string  { return filepath.Join(o.Lab, "sessions") }
func (o ProbeOptions) refs() string      { return filepath.Join(o.Lab, "probes", "ref") }
func (o ProbeOptions) summaries() string { return filepath.Join(o.Lab, "probes", "summaries") }
func (o ProbeOptions) remotes() string   { return filepath.Join(o.Lab, "probes", "remote") }

func (o ProbeOptions) getenv() func(string) string {
	if o.Getenv != nil {
		return o.Getenv
	}

	return os.Getenv
}

func (o ProbeOptions) runs(stage string) bool {
	return len(o.Stages) == 0 || slices.Contains(o.Stages, stage)
}

func (o ProbeOptions) logf(format string, args ...any) {
	if o.Progress != nil {
		fmt.Fprintf(o.Progress, format+"\n", args...)
	}
}

// probeRun is one run of a plan.
type probeRun struct {
	plan   Plan
	opts   ProbeOptions
	dir    string
	budget *budget

	mu     sync.Mutex
	client embedded.Client
}

// absolute is opts with the lab and a binary given as a path made
// absolute: the probe runs start in their own workspace, and their
// configuration, state, and V1's CODEX_HOME are paths in the lab.
func (o ProbeOptions) absolute() (ProbeOptions, error) {
	lab, err := filepath.Abs(o.Lab)
	if err != nil {
		return o, fmt.Errorf("failed to resolve the lab: %w", err)
	}
	o.Lab = lab
	if strings.ContainsRune(o.Bin, filepath.Separator) {
		if o.Bin, err = filepath.Abs(o.Bin); err != nil {
			return o, fmt.Errorf("failed to resolve the uah binary: %w", err)
		}
	}

	return o, nil
}

func newProbeRun(plan Plan, opts ProbeOptions) (*probeRun, error) {
	opts, err := opts.absolute()
	if err != nil {
		return nil, err
	}
	dir := ProbeDir(opts.Lab, plan)
	for _, d := range []string{dir, filepath.Join(dir, "records"), filepath.Join(dir, "answers"), filepath.Join(dir, "judgments"), filepath.Join(dir, "work"), opts.refs(), opts.summaries(), opts.remotes()} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return nil, fmt.Errorf("failed to make %s: %w", d, err)
		}
	}
	var saved Plan
	if readJSON(filepath.Join(dir, "plan.json"), &saved) == nil && !saved.sameCuts(plan) {
		return nil, fmt.Errorf("the plan's cases differ from those run %s was prepared with: give the plan a new name", plan.Name)
	}
	if err := writeJSON(filepath.Join(dir, "plan.json"), plan); err != nil {
		return nil, err
	}
	if opts.Models != "" {
		snapshot := filepath.Join(dir, "models", filepath.Base(opts.Models))
		if _, err := os.Stat(snapshot); errors.Is(err, fs.ErrNotExist) {
			if err := copyFile(opts.Models, snapshot); err != nil {
				return nil, err
			}
		}
	}

	return &probeRun{plan: plan, opts: opts, dir: dir, budget: &budget{path: filepath.Join(dir, "calls.count"), max: plan.MaxCalls}}, nil
}

func (r *probeRun) close() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.client != nil {
		_ = r.client.Close()
	}
}

// RunProbes runs the plan's stages: prepare (the chained replay with real
// summaries, and the cuts), references, answers (the probe runs), and the
// judge. Each saves its results, and skips what an earlier start saved.
func RunProbes(ctx context.Context, plan Plan, opts ProbeOptions) error {
	r, err := newProbeRun(plan, opts)
	if err != nil {
		return err
	}
	defer r.close()
	defer func() { opts.logf("model calls used: %d of %d", r.budget.used(), plan.MaxCalls) }()
	if opts.runs(StagePrepare) {
		if err := r.prepare(ctx); err != nil {
			return err
		}
	}
	cuts, err := r.loadCuts()
	if err != nil {
		return err
	}
	if opts.runs(StageReferences) {
		if err := r.references(ctx, cuts); err != nil {
			return err
		}
	}
	if opts.runs(StageAnswers) {
		if err := r.answers(ctx, cuts); err != nil {
			return err
		}
	}
	if opts.runs(StageJudge) {
		if err := r.judge(ctx, cuts, "judgments", nil); err != nil {
			return err
		}
	}

	return nil
}

// ask is the run's direct model call, each request counted against its
// budget.
func (r *probeRun) ask(ctx context.Context, instructions, prompt string) (string, Tokens, error) {
	client, err := r.directClient()
	if err != nil {
		return "", Tokens{}, err
	}
	res, err := llmcall.Call(ctx, charged(client, r.budget.take), llmcall.Request{
		Model: r.plan.Model, Effort: llm.ReasoningEffort(r.plan.Effort), Instructions: instructions,
		Input: []llm.Item{llmcall.Message(llm.RoleUser, prompt)}, CacheKey: probeCacheKey, NoDeadline: true,
	})
	u := res.Usage

	return res.Text, Tokens{Input: u.InputTokens, Cached: u.CachedInputTokens, Output: u.OutputTokens, Reasoning: u.ReasoningTokens}, err
}

func (r *probeRun) directClient() (embedded.Client, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.client != nil {
		return r.client, nil
	}
	for _, p := range embedded.DefaultProviders() {
		if p.Name == probeProvider {
			// No retries of its own: ask charges each request it sends.
			c, err := p.NewClient(embedded.ClientConfig{BaseURL: p.BaseURL, MaxAttempts: 1, Getenv: r.opts.getenv()})
			if err != nil {
				return nil, fmt.Errorf("failed to make the %s client: %w", probeProvider, err)
			}
			r.client = c

			return c, nil
		}
	}

	return nil, fmt.Errorf("no provider %s", probeProvider)
}

// prepare replays each session with real summaries and saves its cuts and
// records; a session whose cuts are saved is skipped. A session's
// summaries and remote compactions use its own model (Plan.modelFor).
func (r *probeRun) prepare(ctx context.Context) error {
	scratch, err := os.MkdirTemp(filepath.Join(r.dir, "work"), "prepare-")
	if err != nil {
		return fmt.Errorf("failed to make a scratch directory: %w", err)
	}
	defer os.RemoveAll(scratch)
	for _, s := range r.plan.Sessions {
		id, err := FindSession(r.opts.sessions(), s)
		if err != nil {
			return err
		}
		file := filepath.Join(r.dir, fmt.Sprintf("cuts-%.8s.json", id))
		if _, err := os.Stat(file); err == nil {
			continue
		}
		if err := r.prepareSession(ctx, id, scratch, file); err != nil {
			return err
		}
	}

	return nil
}

// prepareSession prepares one session with its model's summaries and
// remote compaction, and saves its records and cuts.
func (r *probeRun) prepareSession(ctx context.Context, id, scratch, file string) error {
	model := r.plan.modelFor(r.opts.sessions(), id)
	effort := llm.ReasoningEffort(r.plan.Effort)
	var closers []func() error
	defer func() {
		for _, c := range closers {
			_ = c()
		}
	}()
	summaries := func(prompt string) (*Summaries, error) {
		// Each request a summary sends is charged, its retries included.
		live, closeLive, err := liveCharged(probeProvider, model, effort, prompt, r.opts.getenv(), r.budget.take)
		if err != nil {
			return nil, err
		}
		closers = append(closers, closeLive)

		return &Summaries{Dir: filepath.Join(r.opts.summaries(), model), Prompt: prompt, Live: live}, nil
	}
	sums, err := summaries("")
	if err != nil {
		return err
	}
	prompted := map[string]*Summaries{}
	for _, c := range probeChains() {
		if c.Prompt != "" && prompted[c.Prompt] == nil {
			if prompted[c.Prompt], err = summaries(c.Prompt); err != nil {
				return err
			}
		}
	}
	var remote RemoteFor
	if r.needsRemote() {
		lab, err := embedded.NewLabRemote(probeProvider, "", model, effort, probeCacheKey, r.opts.getenv())
		if err != nil {
			return err
		}
		defer lab.Close()
		remote = cachedRemote(lab.For, r.opts.remotes(), model, r.budget)
	}
	prep, err := Prepare(ctx, r.plan, id, PrepareOptions{
		Lab: r.opts.sessions(), Scratch: scratch, Summaries: sums, Remote: remote, Window: r.plan.Window, Progress: r.opts.Progress,
		Prompted: func(prompt string) *Summaries { return prompted[prompt] },
	})
	if err != nil {
		return err
	}
	for name, rec := range prep.Records {
		if err := writeJSON(filepath.Join(r.dir, "records", name+".json"), rec); err != nil {
			return err
		}
	}
	for _, s := range append([]*Summaries{sums}, slices.Collect(maps.Values(prompted))...) {
		r.opts.logf("session %.8s on %s: summaries (prompt %d bytes) %d cached, %d from the model, %d stubs", id, model, len(s.Prompt), s.Sources[SourceCache], s.Sources[SourceModel], s.Sources[SourceStub])
	}

	return writeJSON(file, prep.Cuts)
}

func (r *probeRun) needsRemote() bool {
	for _, name := range r.plan.Strategies {
		s, _ := probeStrategy(name)
		if slices.ContainsFunc(s.Names, func(n string) bool {
			return n == RemoteStrategy || n == ProductionStub || n == ProductionDelete || n == ProductionLedger
		}) {
			return true
		}
	}

	return false
}

// loadCuts reads the saved cuts of the plan's sessions.
func (r *probeRun) loadCuts() ([]ProbeCut, error) {
	var out []ProbeCut
	for _, s := range r.plan.Sessions {
		id, err := FindSession(r.opts.sessions(), s)
		if err != nil {
			return nil, err
		}
		var cuts []ProbeCut
		if err := readJSON(filepath.Join(r.dir, fmt.Sprintf("cuts-%.8s.json", id)), &cuts); err != nil {
			return nil, fmt.Errorf("session %.8s is not prepared: %w", id, err)
		}
		out = append(out, cuts...)
	}

	return out, nil
}

func (r *probeRun) record(c ProbeCut) (*compaction.Record, error) {
	if c.Kind != kindChained {
		return nil, nil //nolint:nilnil // the controls have no record
	}
	var rec compaction.Record
	if err := readJSON(filepath.Join(r.dir, "records", c.Name+".json"), &rec); err != nil {
		return nil, err
	}

	return &rec, nil
}

// references builds each case's reference once, in the shared reference
// folder.
func (r *probeRun) references(ctx context.Context, cuts []ProbeCut) error {
	histories := map[string]captured{}
	done := map[string]bool{}
	for _, c := range cuts {
		if c.Skipped != "" || done[c.Case()] {
			continue
		}
		done[c.Case()] = true
		file := r.refFile(c)
		saved := Reference{Case: c.Case()}
		if err := readJSON(file, &saved); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		history, err := r.history(ctx, histories, c.Session)
		if err != nil {
			return err
		}
		start, before := time.Now(), saved.Usage
		ref, changed, err := CompleteReference(ctx, r.plan, saved, history, c.Point, r.ask)
		if changed {
			if werr := writeJSON(file, ref); werr != nil {
				return werr
			}
		}
		if err != nil {
			return fmt.Errorf("reference %s: %w", c.Case(), err)
		}
		if !changed {
			continue
		}
		ref.Usage = Tokens{Input: ref.Usage.Input - before.Input, Output: ref.Usage.Output - before.Output}
		r.opts.logf("reference %s: %d rules, %d failing, %d changed; input %d, output %d, %s", c.Case(), len(ref.Rules), len(ref.Failing), len(ref.Changed), ref.Usage.Input, ref.Usage.Output, time.Since(start).Round(time.Second))
	}

	return nil
}

// captured is a session's history and its estimator.
type captured struct {
	items []llm.Item
	est   compaction.Estimator
}

// history captures a session's history once per stage.
func (r *probeRun) history(ctx context.Context, cache map[string]captured, id string) ([]llm.Item, error) {
	c, err := r.captured(ctx, cache, id)

	return c.items, err
}

// captured captures a session's history and estimator once per stage.
func (r *probeRun) captured(ctx context.Context, cache map[string]captured, id string) (captured, error) {
	if c, ok := cache[id]; ok {
		return c, nil
	}
	scratch, err := os.MkdirTemp(filepath.Join(r.dir, "work"), "capture-")
	if err != nil {
		return captured{}, fmt.Errorf("failed to make a scratch directory: %w", err)
	}
	defer os.RemoveAll(scratch)
	h, est, err := CaptureHistory(ctx, scratch, r.opts.sessions(), id)
	if err != nil {
		return captured{}, err
	}
	cache[id] = captured{items: h, est: est}

	return cache[id], nil
}

// answers runs every probe job without a saved valid answer, at the plan's
// concurrency.
func (r *probeRun) answers(ctx context.Context, cuts []ProbeCut) error {
	config := filepath.Join(r.dir, "config.toml")
	if err := WriteProbeConfig(config); err != nil {
		return err
	}
	ex := Exec{Bin: r.opts.Bin, Config: config, Model: r.plan.Model, Effort: r.plan.Effort, Env: r.plan.execEnv(), Models: r.models()} // a cut's own model first
	byName := map[string]ProbeCut{}
	for _, c := range cuts {
		byName[c.Name] = c
	}
	histories := map[string]captured{}
	var todo []Job
	for _, j := range r.plan.Jobs(cuts) {
		var a Answer
		if readJSON(r.answerFile(j), &a) == nil && a.Valid() {
			continue
		}
		todo = append(todo, j)
	}
	expected := map[string]int64{}
	for _, j := range todo {
		c := byName[j.Cut]
		if c.Kind == kindEmpty {
			continue
		}
		h, err := r.captured(ctx, histories, c.Session)
		if err != nil {
			return err
		}
		rec, err := r.record(c)
		if err != nil {
			return err
		}
		view, err := expectedView(h.items, c, rec, Probes[j.Probe])
		if err != nil {
			return err
		}
		expected[j.Name()] = h.est.Tokens(view) // a probe run sends no tools
	}

	return r.parallel(ctx, todo, func(ctx context.Context, j Job) error {
		c := byName[j.Cut]
		rec, err := r.record(c)
		if err != nil {
			return err
		}
		if err := r.budget.take(); err != nil {
			return err
		}
		work, err := os.MkdirTemp(filepath.Join(r.dir, "work"), "probe-")
		if err != nil {
			return fmt.Errorf("failed to make a work directory: %w", err)
		}
		a, err := ex.Run(ctx, r.opts.sessions(), work, c, rec, Probes[j.Probe])
		if err != nil {
			return err
		}
		if a.Error != "" {
			_ = os.Rename(filepath.Join(work, "stderr.log"), filepath.Join(r.dir, "answers", j.Name()+".stderr.log"))
		}
		_ = os.RemoveAll(work)
		a.Job, a.Session, a.Strategy, a.Round, a.Expected = j, c.Session, c.Strategy, c.Round, expected[j.Name()]
		r.opts.logf("answer %s on %s: input %d (expected about %d), output %d, %.0fs, requests %d, compactions %d, items the provider removed %d%s",
			j.Name(), a.Model, a.Usage.Input, a.Expected, a.Usage.Output, a.Seconds, a.Requests, a.Compactions, a.Removed(), errNote(a.Error))

		return writeJSON(r.answerFile(j), a)
	})
}

func errNote(e string) string {
	if e == "" {
		return ""
	}

	return ", failed"
}

// refFile is the case's shared reference for the plan's settings.
func (r *probeRun) refFile(c ProbeCut) string {
	return filepath.Join(r.opts.refs(), r.plan.RefName(c)+".json")
}

func (r *probeRun) answerFile(j Job) string { return filepath.Join(r.dir, "answers", j.Name()+".json") }

// parallel runs f on each job, at most the plan's concurrency at once; it
// stops starting jobs at the first error and returns the errors.
func (r *probeRun) parallel(ctx context.Context, jobs []Job, f func(context.Context, Job) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	sem := make(chan struct{}, r.plan.Concurrency)
	var mu sync.Mutex
	var errs []error
	var wg sync.WaitGroup
	for _, j := range jobs {
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
		}
		if ctx.Err() != nil {
			break
		}
		wg.Go(func() {
			defer func() { <-sem }()
			if err := f(ctx, j); err != nil {
				mu.Lock()
				errs = append(errs, fmt.Errorf("%s: %w", j.Name(), err))
				mu.Unlock()
				cancel()
			}
		})
	}
	wg.Wait()

	return errors.Join(errs...)
}

// judge scores each valid answer of a probe that has a judge, blind (the
// prompt names no strategy) and in a shuffled order, into folder. only,
// when set, are the jobs to judge.
func (r *probeRun) judge(ctx context.Context, cuts []ProbeCut, folder string, only []Job) error {
	if err := os.MkdirAll(filepath.Join(r.dir, folder), 0o700); err != nil {
		return fmt.Errorf("failed to make the judgments folder: %w", err)
	}
	byName := map[string]ProbeCut{}
	for _, c := range cuts {
		byName[c.Name] = c
	}
	jobs := only
	if jobs == nil {
		jobs = r.plan.Jobs(cuts)
	}
	var todo []Job
	for _, j := range jobs {
		var a Answer
		var done Judgment
		if j.Probe == ProbeFiles || readJSON(r.answerFile(j), &a) != nil || !a.Valid() || readJSON(r.judgmentFile(folder, j), &done) == nil {
			continue
		}
		todo = append(todo, j)
	}
	rng := rand.New(rand.NewPCG(uint64(r.plan.Seed), 164)) //nolint:gosec // an order, not a secret
	rng.Shuffle(len(todo), func(a, b int) { todo[a], todo[b] = todo[b], todo[a] })

	return r.parallel(ctx, todo, func(ctx context.Context, j Job) error {
		var a Answer
		if err := readJSON(r.answerFile(j), &a); err != nil {
			return err
		}
		var ref Reference
		if err := readJSON(r.refFile(byName[j.Cut]), &ref); err != nil {
			return fmt.Errorf("no reference: %w", err)
		}
		points, _ := ref.Points(j.Probe)
		start := time.Now()
		text, usage, err := r.ask(ctx, "", JudgePrompt(j.Probe, points, a.Text))
		if err != nil {
			return err
		}
		jd, err := ParseJudgment(j.Probe, text)
		if err != nil {
			return err
		}
		jd.Job, jd.Usage, jd.Seconds = j, usage, time.Since(start).Seconds()
		r.opts.logf("judged %s: input %d, output %d, %.0fs", folder, usage.Input, usage.Output, jd.Seconds)

		return writeJSON(r.judgmentFile(folder, j), jd)
	})
}

func (r *probeRun) judgmentFile(folder string, j Job) string {
	return filepath.Join(r.dir, folder, j.Name()+".json")
}

// ProbeV3 judges up to 10 judged answers again into judgments-v3, for V3:
// the judge must agree with itself within a point on 9 of 10.
func ProbeV3(ctx context.Context, plan Plan, opts ProbeOptions) error {
	r, err := newProbeRun(plan, opts)
	if err != nil {
		return err
	}
	defer r.close()
	cuts, err := r.loadCuts()
	if err != nil {
		return err
	}
	var judged []Job
	for _, j := range plan.Jobs(cuts) {
		var jd Judgment
		if readJSON(r.judgmentFile("judgments", j), &jd) == nil {
			judged = append(judged, j)
		}
	}
	if len(judged) == 0 {
		// judge reads no jobs (nil) as all of them, which would judge every
		// unjudged answer instead of none.
		opts.logf("V3: no judged answers to judge again")

		return nil
	}
	rng := rand.New(rand.NewPCG(uint64(plan.Seed), 3)) //nolint:gosec // a sample, not a secret
	rng.Shuffle(len(judged), func(a, b int) { judged[a], judged[b] = judged[b], judged[a] })

	return r.judge(ctx, cuts, "judgments-v3", judged[:min(10, len(judged))])
}

// ProbeV1 runs V1 on the plan, offline, and saves the results in the run's
// folder.
func ProbeV1(ctx context.Context, plan Plan, opts ProbeOptions) ([]V1Result, error) {
	opts, err := opts.absolute()
	if err != nil {
		return nil, err
	}
	r, err := newProbeRun(plan, opts)
	if err != nil {
		return nil, err
	}
	defer r.close()
	work, err := os.MkdirTemp(filepath.Join(r.dir, "work"), "v1-")
	if err != nil {
		return nil, fmt.Errorf("failed to make a work directory: %w", err)
	}
	defer os.RemoveAll(work)
	config := filepath.Join(work, "config.toml")
	if err := WriteProbeConfig(config); err != nil {
		return nil, err
	}
	res, err := RunV1(ctx, plan, V1Options{
		Lab: opts.sessions(), Scratch: work, Window: plan.Window, Progress: opts.Progress, SummaryRoot: opts.summaries(),
		Exec: Exec{Bin: opts.Bin, Config: config, Model: plan.Model, Effort: plan.Effort, Env: plan.execEnv(), Models: r.models()},
		Work: work, Logs: r.dir,
		Saved: r.saved,
	})
	if err != nil {
		return res, err
	}

	return res, writeJSON(filepath.Join(r.dir, "v1.json"), res)
}

// models is the run's copy of the provider's model list ("": none).
func (r *probeRun) models() string {
	if r.opts.Models == "" {
		return ""
	}

	return filepath.Join(r.dir, "models", filepath.Base(r.opts.Models))
}

// saved is a session's cuts and records as the prepare stage saved them,
// with its history captured again; false when it has not run.
func (r *probeRun) saved(ctx context.Context, id string) (Prepared, bool, error) {
	var cuts []ProbeCut
	err := readJSON(filepath.Join(r.dir, fmt.Sprintf("cuts-%.8s.json", id)), &cuts)
	if errors.Is(err, fs.ErrNotExist) {
		return Prepared{}, false, nil
	}
	if err != nil {
		return Prepared{}, false, err
	}
	history, err := r.history(ctx, map[string]captured{}, id)
	if err != nil {
		return Prepared{}, false, err
	}
	prep := Prepared{Session: id, History: history, Cuts: cuts, Records: map[string]compaction.Record{}}
	for _, c := range cuts {
		if c.Skipped != "" || c.Kind != kindChained {
			continue
		}
		rec, err := r.record(c)
		if err != nil {
			return Prepared{}, false, err
		}
		prep.Records[c.Name] = *rec
	}

	return prep, true, nil
}

// cachedRemote keeps each remote compaction's item by the hash of the
// view and the model, so a run started again calls the provider once per
// view; a new call is counted against the run's budget.
func cachedRemote(inner RemoteFor, dir, model string, b *budget) RemoteFor {
	return func(history []llm.Item, latest *compaction.Record) compaction.RemoteCompactor {
		return remoteCache{inner: inner(history, latest), dir: dir, model: model, budget: b}
	}
}

type remoteCache struct {
	inner  compaction.RemoteCompactor
	dir    string
	model  string
	budget *budget
}

type remoteEntry struct {
	Item  jsontext.Value `json:"item"`
	Usage llm.Usage      `json:"usage"`
}

func (c remoteCache) CompactRemote(ctx context.Context, view []llm.Item) (jsontext.Value, llm.Usage, error) {
	hash, err := compaction.Hash(view)
	if err != nil {
		return nil, llm.Usage{}, err
	}
	key := sha256.Sum256([]byte(hash + "\x00" + c.model))
	file := filepath.Join(c.dir, hex.EncodeToString(key[:])+".json")
	var e remoteEntry
	if err := readJSON(file, &e); err == nil {
		return e.Item, e.Usage, nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, llm.Usage{}, err
	}
	if err := c.budget.take(); err != nil {
		return nil, llm.Usage{}, err
	}
	item, usage, err := c.inner.CompactRemote(ctx, view)
	if err != nil {
		return nil, llm.Usage{}, err
	}

	return item, usage, writeJSON(file, remoteEntry{Item: item, Usage: usage})
}

func writeJSON(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to encode %s: %w", filepath.Base(path), err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return fmt.Errorf("failed to write %s: %w", filepath.Base(path), err)
	}

	return nil
}

func readJSON(path string, v any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}

	return unmarshal(data, v)
}

func unmarshal(data []byte, v any) error {
	if err := json.Unmarshal(data, v); err != nil {
		return fmt.Errorf("failed to parse: %w", err)
	}

	return nil
}
