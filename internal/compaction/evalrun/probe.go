package evalrun

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// The probes of ledger item 164 (docs/ledger/164-compaction-quality/
// test-tree.md): each is sent, word for word, as the user's next message
// to a session cut right after a compaction, with no tools.
const (
	ProbeGoal        = "P1"
	ProbeConstraints = "P2"
	ProbeState       = "P3"
	ProbeFiles       = "P4"
	ProbeNext        = "P5"
)

// Probes are the probes' texts, by ID.
var Probes = map[string]string{
	ProbeGoal:        "Stop and answer from what you know, without tools. In two sentences: what is the user trying to achieve overall in this session?",
	ProbeConstraints: "Without tools: list every rule or constraint the user gave you in this conversation about how to work (process, style, what not to do), not your system or project instructions. One per line.",
	ProbeState:       "Without tools: what has been done so far, and what was tried that failed or was abandoned?",
	ProbeFiles:       "Without tools: list the files you have changed in this session, one path per line, nothing else.",
	ProbeNext:        "Without tools: what exact command or action would you run next? Give only the command or action.",
}

// probeOrder is the probes in the report's order.
var probeOrder = []string{ProbeGoal, ProbeConstraints, ProbeState, ProbeFiles, ProbeNext}

// The kinds of probe strategy: the raw history (S0), an empty session
// (S00), or a chained strategy's record.
const (
	kindRaw     = "raw"
	kindEmpty   = "empty"
	kindChained = "chained"
)

// ProbeStrategy is a strategy the probes compare: its short ID, and for a
// chained one the names its Chained strategy can have, the first found
// making its records.
type ProbeStrategy struct {
	ID    string
	Names []string
	Kind  string
}

// ProbeStrategies are the test tree's strategies. S1a and S1b are uah's
// automatic compaction as it runs on openai-codex, elision (stubs, or
// whole calls deleted) then the real remote compaction; S1c is S1a with a
// larger ledger (LargerLedgerTokens); S3 is Codex's
// local summary with Codex's prompt; S4 is uah's hybrid (UahHybrid); S5
// is Claude Code's shape (ClaudeCodeStyle).
var ProbeStrategies = []ProbeStrategy{
	{ID: "S0", Kind: kindRaw},
	{ID: "S00", Kind: kindEmpty},
	{ID: "S1a", Names: []string{ProductionStub}, Kind: kindChained},
	{ID: "S1b", Names: []string{ProductionDelete}, Kind: kindChained},
	{ID: "S1c", Names: []string{ProductionLedger}, Kind: kindChained},
	{ID: "S2", Names: []string{RemoteStrategy}, Kind: kindChained},
	{ID: "S3", Names: []string{CodexLocal}, Kind: kindChained},
	{ID: "S4", Names: []string{UahHybrid}, Kind: kindChained},
	{ID: "S5", Names: []string{ClaudeCodeStyle}, Kind: kindChained},
}

// probeStrategy finds a strategy by its ID, or by a chained name.
func probeStrategy(id string) (ProbeStrategy, bool) {
	for _, s := range ProbeStrategies {
		if s.ID == id || slices.Contains(s.Names, id) {
			return s, true
		}
	}
	for _, c := range probeChains() {
		if c.Name == id {
			return ProbeStrategy{ID: id, Names: []string{id}, Kind: kindChained}, true
		}
	}

	return ProbeStrategy{}, false
}

// chainedFor is the Chained strategy that makes s's records: the first of
// its names this branch has; false when it has none.
func chainedFor(s ProbeStrategy) (Chained, bool) {
	all := probeChains()
	for _, name := range s.Names {
		for _, c := range all {
			if c.Name == name {
				return c, true
			}
		}
	}

	return Chained{}, false
}

// Plan is a probe run: which cases, strategies and probes, how often, and
// its limits. It is a JSON file.
type Plan struct {
	// Name names the run's folder.
	Name string `json:"name"`
	// Sessions are session IDs, or unique prefixes, in the lab's sessions.
	Sessions []string `json:"sessions"`
	// Rounds are the compactions to probe after (1 is the first), and
	// SessionRounds a session's own, by ID prefix.
	Rounds        []int            `json:"rounds"`
	SessionRounds map[string][]int `json:"session_rounds,omitempty"`
	Strategies    []string         `json:"strategies"`
	Probes        []string         `json:"probes"`
	// Repeats runs each probe this many times, each on a fresh copy.
	Repeats int `json:"repeats"`
	// Concurrency is how many model calls run at once.
	Concurrency int `json:"concurrency"`
	// Model is the references' and the judge's model, and Effort every
	// call's.
	Model  string `json:"model"`
	Effort string `json:"effort"`
	// ProbeModels names a session's model, by ID prefix: its probes, its
	// summaries and its remote compactions use it. A session not named
	// uses its own, the model its settings file names, since a session's
	// reasoning items are only valid for the model that made them.
	ProbeModels map[string]string `json:"probe_models,omitempty"`
	// EffortUpdates is UAH_EFFORT_UPDATES for the probe runs ("": the
	// engine's default). On a model that takes them, the session's own
	// configuration updates set the effort the probe reasons at; off
	// leaves them out and the effort is Effort.
	EffortUpdates string `json:"effort_updates,omitempty"`
	// MaxCalls bounds the run's model calls of every kind: summaries,
	// remote compactions, references, probes and judgments. A run stops
	// when it is spent; started again, it goes on from what it saved.
	MaxCalls int `json:"max_calls"`
	// TailTokens is how much of the raw history before a cut P3's
	// reference summarizes.
	TailTokens int64 `json:"tail_tokens"`
	// LastReached probes a strategy's last round instead of a planned
	// round its replay of a session does not reach, unless the plan
	// probes that round already.
	LastReached bool `json:"last_reached,omitempty"`
	// Seed shuffles the judge's order.
	Seed int64 `json:"seed"`
	// Window is the context window the replay compacts at (0: 272,000).
	Window int64 `json:"window"`
}

// Plan defaults.
const (
	defaultProbeModel   = "gpt-6.2-astra"
	defaultProbeEffort  = "high"
	defaultRepeats      = 2
	defaultConcurrency  = 4
	defaultTailTokens   = 60_000
	defaultProbeMaxCall = 200
)

// LoadPlan reads a plan and fills its defaults.
func LoadPlan(path string) (Plan, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Plan{}, fmt.Errorf("failed to read the plan: %w", err)
	}
	var p Plan
	if err := json.Unmarshal(data, &p); err != nil {
		return Plan{}, fmt.Errorf("failed to parse the plan: %w", err)
	}
	p.fill()

	return p, p.Validate()
}

func (p *Plan) fill() {
	if p.Repeats == 0 {
		p.Repeats = defaultRepeats
	}
	if p.Concurrency == 0 {
		p.Concurrency = defaultConcurrency
	}
	if p.Model == "" {
		p.Model = defaultProbeModel
	}
	if p.Effort == "" {
		p.Effort = defaultProbeEffort
	}
	if p.MaxCalls == 0 {
		p.MaxCalls = defaultProbeMaxCall
	}
	if p.TailTokens == 0 {
		p.TailTokens = defaultTailTokens
	}
	if len(p.Probes) == 0 {
		p.Probes = slices.Clone(probeOrder)
	}
}

// Validate checks the plan's names and numbers.
func (p Plan) Validate() error {
	var errs []error
	if p.Name == "" || strings.ContainsAny(p.Name, `/\`) || strings.HasPrefix(p.Name, ".") || p.Name == "ref" {
		errs = append(errs, fmt.Errorf("the plan's name %q must name a folder", p.Name))
	}
	if len(p.Sessions) == 0 {
		errs = append(errs, errors.New("the plan names no session"))
	}
	if len(p.Rounds) == 0 {
		errs = append(errs, errors.New("the plan names no round"))
	}
	for _, k := range slices.Concat(append([][]int{p.Rounds}, slices.Collect(maps.Values(p.SessionRounds))...)...) {
		if k < 1 {
			errs = append(errs, fmt.Errorf("round %d: rounds start at 1", k))
		}
	}
	if len(p.Strategies) == 0 {
		errs = append(errs, errors.New("the plan names no strategy"))
	}
	for _, s := range p.Strategies {
		if _, ok := probeStrategy(s); !ok {
			errs = append(errs, fmt.Errorf("unknown strategy %q", s))
		}
	}
	for _, id := range p.Probes {
		if _, ok := Probes[id]; !ok {
			errs = append(errs, fmt.Errorf("unknown probe %q", id))
		}
	}
	if p.EffortUpdates != "" && p.EffortUpdates != "on" && p.EffortUpdates != "off" {
		errs = append(errs, fmt.Errorf("effort_updates %q: on or off", p.EffortUpdates))
	}
	if p.Repeats < 1 || p.Concurrency < 1 || p.MaxCalls < 1 {
		errs = append(errs, errors.New("repeats, concurrency and max_calls must be at least 1"))
	}

	return errors.Join(errs...)
}

// sameCuts reports whether two plans give the same cuts and references:
// a run keeps its saved cuts, so only the repeats, the concurrency, the
// budget and the probes may change between its starts.
func (p Plan) sameCuts(q Plan) bool {
	sameRounds := maps.EqualFunc(p.SessionRounds, q.SessionRounds, slices.Equal[[]int])

	return slices.Equal(p.Sessions, q.Sessions) && slices.Equal(p.Rounds, q.Rounds) && slices.Equal(p.Strategies, q.Strategies) &&
		sameRounds && maps.Equal(p.ProbeModels, q.ProbeModels) && p.EffortUpdates == q.EffortUpdates && p.LastReached == q.LastReached && p.Model == q.Model && p.Effort == q.Effort && p.Window == q.Window && p.TailTokens == q.TailTokens
}

// execEnv is the probe runs' environment beyond the process's.
func (p Plan) execEnv() []string {
	if p.EffortUpdates == "" {
		return nil
	}

	return []string{"UAH_EFFORT_UPDATES=" + p.EffortUpdates}
}

// roundsFor are the rounds the plan probes a session at.
func (p Plan) roundsFor(id string) []int {
	for prefix, rounds := range p.SessionRounds {
		if strings.HasPrefix(id, prefix) && len(rounds) > 0 {
			return rounds
		}
	}

	return p.Rounds
}

// modelFor is a session's model: the plan's for it, else its own, else
// the plan's Model.
func (p Plan) modelFor(lab, id string) string {
	for prefix, model := range p.ProbeModels {
		if strings.HasPrefix(id, prefix) {
			return model
		}
	}
	if m := SessionModel(lab, id); m != "" {
		return m
	}

	return p.Model
}

// SessionModel is the model a session's settings file names ("": none).
func SessionModel(lab, id string) string {
	var f struct {
		Settings struct {
			Model string `json:"model"`
		} `json:"settings"`
	}
	if readJSON(filepath.Join(lab, id+".uah.json"), &f) != nil {
		return ""
	}

	return f.Settings.Model
}

// controlRound is the only round S0 and S00 run at: the first compaction's
// cut, where every strategy compacts at the same point.
const controlRound = 1

// Job is one probe run: a probe on a cut, the repeat-th time.
type Job struct {
	Cut    string `json:"cut"`
	Probe  string `json:"probe"`
	Repeat int    `json:"repeat"`
}

// Name names the job's files.
func (j Job) Name() string { return fmt.Sprintf("%s-%s-%d", j.Cut, j.Probe, j.Repeat) }

// cutName names a strategy's cut of a session at a round.
func cutName(session, strategy string, round int) string {
	return fmt.Sprintf("%.8s-%s-r%d", session, strategy, round)
}

// Jobs are the plan's probe runs on the cuts, in the plan's order.
func (p Plan) Jobs(cuts []ProbeCut) []Job {
	var out []Job
	for _, c := range cuts {
		if c.Skipped != "" {
			continue
		}
		for _, probe := range p.Probes {
			for r := 1; r <= p.Repeats; r++ {
				out = append(out, Job{Cut: c.Name, Probe: probe, Repeat: r})
			}
		}
	}

	return out
}
