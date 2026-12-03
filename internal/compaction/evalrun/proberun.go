package evalrun

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/engine/embedded"
	"github.com/viktordanov/uah/internal/models"
)

// Exec runs probes with a uah binary (M3): `uah exec` on the cut's session
// in a scratch state directory, no tools, read-only, in an empty
// workspace, one probe per run on a fresh copy. Config is the scratch
// configuration file, which turns automatic compaction off: a cut is at or
// over the limit, so the run would otherwise compact again by itself.
type Exec struct {
	Bin, Config   string
	Model, Effort string
	// BaseURL and Env point the run at a fake model, for V1 (""/nil: the
	// provider and the environment as they are).
	BaseURL string
	Env     []string
	// Models is the provider's model list as uah caches it
	// (<state>/models/openai-codex.json), put in each run's state so the run
	// knows the model as the session did: whether it takes effort updates,
	// for one. Without it, a model the bundled list lacks (gpt-6.2-astra)
	// gets none, and the history's items change ("": none).
	Models  string
	Timeout time.Duration
}

// probeConfig is the probe runs' configuration file: no automatic
// compaction, no remote compaction, so the request is the record's view.
const probeConfig = "auto_compact_percent = 0\nremote_compaction = false\n"

// WriteProbeConfig writes the probe runs' configuration file to path.
func WriteProbeConfig(path string) error {
	if err := os.WriteFile(path, []byte(probeConfig), 0o600); err != nil {
		return fmt.Errorf("failed to write the probe configuration: %w", err)
	}

	return nil
}

// Answer is a probe run's result. Text stays in the lab; reports carry
// the numbers.
type Answer struct {
	Job      Job     `json:"job"`
	Session  string  `json:"session"`
	Strategy string  `json:"strategy"`
	Round    int     `json:"round"`
	Model    string  `json:"model"`
	Text     string  `json:"text"`
	Usage    Tokens  `json:"usage"`
	Seconds  float64 `json:"seconds"`
	// Requests are the run's model responses, and Compactions its
	// compactions: a valid probe run has one and none.
	Requests    int `json:"requests"`
	Compactions int `json:"compactions"`
	// Expected is the estimate of the request the run should send.
	Expected int64 `json:"expected"`
	// Transformations are what the provider changed in each response's
	// input before the model read it (its input_transformations), from the
	// run's log; Warnings are the run's input_transformed events.
	Transformations []Transformation `json:"transformations,omitempty"`
	Warnings        int              `json:"warnings,omitempty"`
	Error           string           `json:"error,omitempty"`
}

// Tokens are a response's usage.
type Tokens struct {
	Input     int64 `json:"input"`
	Cached    int64 `json:"cached_input"`
	Output    int64 `json:"output"`
	Reasoning int64 `json:"reasoning"`
}

func (t Tokens) add(u Tokens) Tokens {
	return Tokens{Input: t.Input + u.Input, Cached: t.Cached + u.Cached, Output: t.Output + u.Output, Reasoning: t.Reasoning + u.Reasoning}
}

// Transformation is one response's input changes, as the engine logs
// them: the request's kind (turn, direct), the model, the items removed,
// and the changes grouped ("reasoning removed prefix_mismatch: 3").
type Transformation struct {
	Kind    string `json:"kind"`
	Model   string `json:"model"`
	Removed int    `json:"removed"`
	Changes string `json:"changes"`
	// Counts are Changes by item type, action and reason.
	Counts []InputCount `json:"counts,omitempty"`
}

// InputCount is how many items of a type the provider changed with an
// action (removed) for a reason (prefix_mismatch).
type InputCount struct {
	Type   string `json:"type"`
	Action string `json:"action"`
	Reason string `json:"reason"`
	Count  int    `json:"count"`
}

// parseCounts reads the engine's grouped changes: "<type> <action>
// <reason>: <count>", joined by "; ".
func parseCounts(changes string) []InputCount {
	var out []InputCount
	for part := range strings.SplitSeq(changes, "; ") {
		head, n, ok := strings.Cut(part, ": ")
		count, err := strconv.Atoi(strings.TrimSpace(n))
		if !ok || err != nil {
			continue
		}
		f := strings.SplitN(strings.TrimSpace(head), " ", 3)
		c := InputCount{Count: count}
		for i, v := range f {
			switch i {
			case 0:
				c.Type = v
			case 1:
				c.Action = v
			case 2:
				c.Reason = v
			}
		}
		out = append(out, c)
	}

	return out
}

// ChangeCounts sums the run's changes by action and reason.
func (a Answer) ChangeCounts() map[string]int {
	out := map[string]int{}
	for _, t := range a.Transformations {
		for _, c := range t.Counts {
			out[strings.TrimSpace(c.Type+" "+c.Action+" "+c.Reason)] += c.Count
		}
	}

	return out
}

// Removed is how many input items the provider removed in the run.
func (a Answer) Removed() int {
	n := 0
	for _, t := range a.Transformations {
		n += t.Removed
	}

	return n
}

// Valid reports whether the run answered with one request and no
// compaction.
func (a Answer) Valid() bool { return a.Error == "" && a.Requests == 1 && a.Compactions == 0 }

// Run runs one probe on the cut in work, which it fills and leaves.
func (e Exec) Run(ctx context.Context, lab, work string, c ProbeCut, rec *compaction.Record, probe string) (Answer, error) {
	// The run starts in its workspace, so every path it gets is absolute:
	// a relative --lab or --bin names a path in the launching directory.
	work, err := filepath.Abs(work)
	if err != nil {
		return Answer{}, fmt.Errorf("failed to resolve the work directory: %w", err)
	}
	config, err := filepath.Abs(e.Config)
	if err != nil {
		return Answer{}, fmt.Errorf("failed to resolve the probe configuration: %w", err)
	}
	bin := e.Bin
	if strings.ContainsRune(bin, filepath.Separator) {
		if bin, err = filepath.Abs(bin); err != nil {
			return Answer{}, fmt.Errorf("failed to resolve the uah binary: %w", err)
		}
	}
	state, ws := filepath.Join(work, "state"), filepath.Join(work, "workspace")
	for _, d := range []string{state, ws} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return Answer{}, fmt.Errorf("failed to make %s: %w", d, err)
		}
	}
	if e.Models != "" {
		if err := copyFile(e.Models, filepath.Join(models.CacheDir(state), filepath.Base(e.Models))); err != nil {
			return Answer{}, err
		}
	}
	// The provider and its endpoint are pinned: the run sends the session's
	// content, which goes only where preparation and judging send it (or to
	// V1's fake endpoint), whatever UAH_LLM_PROVIDER or UAH_LLM_BASE_URL say.
	args := []string{"exec", "--config", config, "--state-dir", state, "--provider", probeProvider}
	if c.Kind != kindEmpty {
		if err := WriteProbeSession(lab, state, c, rec); err != nil {
			return Answer{}, err
		}
		args = append(args, "--session", c.Session)
	}
	model := cmp.Or(c.Model, e.Model)
	// The engine logs every response's input changes at info. Adaptive
	// effort, which the sessions turned on, stays off, so the effort is the
	// plan's (or what the session's own effort updates set).
	args = append(args, "--tools", "", "--sandbox", "read-only", "-C", ws, "-m", model, "-e", e.Effort, "--adaptive-effort", "off",
		"--json", "--max-attempts", "1", "--log-level", "info")
	if base := cmp.Or(e.BaseURL, providerBaseURL(probeProvider)); base != "" {
		args = append(args, "--base-url", base)
	}
	args = append(args, probe)
	timeout := e.Timeout
	if timeout == 0 {
		timeout = 20 * time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = ws
	cmd.Env = probeEnv(os.Environ(), e.Env)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	start := time.Now()
	runErr := cmd.Run()
	a := parseStream(stdout.Bytes())
	a.Model, a.Seconds = model, time.Since(start).Seconds()
	a.Transformations = parseTransformations(stderr.Bytes())
	if runErr != nil && a.Error == "" {
		// The run's output can hold session content, so the error names
		// only the exit; its logs stay in the lab.
		a.Error = fmt.Sprintf("the probe run failed: %v", runErr)
	}
	if a.Error != "" {
		_ = os.WriteFile(filepath.Join(work, "stderr.log"), stderr.Bytes(), 0o600)
		_ = os.WriteFile(filepath.Join(work, "stdout.log"), stdout.Bytes(), 0o600)
	}

	return a, nil
}

// routingEnv are the variables that send a uah run to another provider or
// endpoint; a probe run leaves the parent's out.
var routingEnv = []string{"UAH_LLM_PROVIDER", "UAH_LLM_BASE_URL"}

// probeEnv is a probe run's environment: parent without routingEnv, then
// extra (V1's fake-endpoint settings, which the run's flags already pin).
func probeEnv(parent, extra []string) []string {
	out := make([]string, 0, len(parent)+len(extra))
	for _, kv := range parent {
		name, _, _ := strings.Cut(kv, "=")
		if !slices.Contains(routingEnv, name) {
			out = append(out, kv)
		}
	}

	return append(out, extra...)
}

// providerBaseURL is a provider's default endpoint ("": no such provider).
func providerBaseURL(name string) string {
	for _, p := range embedded.DefaultProviders() {
		if p.Name == name {
			return p.BaseURL
		}
	}

	return ""
}

// streamEvent is the part of a `uah exec --json` event a probe reads.
type streamEvent struct {
	Type    string `json:"type"`
	Text    string `json:"text"`
	Final   bool   `json:"final"`
	Message string `json:"message"`
	Detail  string `json:"detail"`
	Error   string `json:"error"`
	Usage   Tokens `json:"usage"`
}

// parseStream reads a probe run's answer, usage, and errors from its
// event stream.
func parseStream(out []byte) Answer {
	var a Answer
	var last string
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	for sc.Scan() {
		var e streamEvent
		if json.Unmarshal(sc.Bytes(), &e) != nil {
			continue
		}
		switch e.Type {
		case "model_responded":
			a.Requests++
			a.Usage.Input += e.Usage.Input
			a.Usage.Cached += e.Usage.Cached
			a.Usage.Output += e.Usage.Output
			a.Usage.Reasoning += e.Usage.Reasoning
		case "compaction_started":
			a.Compactions++
		case "compacted":
			// A saved compaction that does not match the history is reported
			// with an error and no start, and the run sends the whole history:
			// the answer is not the strategy's.
			if e.Error != "" && a.Error == "" {
				a.Error = "the saved compaction did not apply: " + e.Error
			}
		case "assistant_message":
			last = e.Text
			if e.Final {
				a.Text = e.Text
			}
		case "input_transformed":
			a.Warnings++
		case "error", "runner_error", "run_failed":
			a.Error = strings.TrimSpace(e.Message + " " + e.Detail)
		}
	}
	if a.Text == "" {
		a.Text = last
	}

	return a
}

// transformedLog is the message of the engine's log line for a response's
// input changes (internal/engine/embedded/inputchanges.go).
const transformedLog = `msg="the provider changed the request's input"`

// logAttr is one key=value of a log line, the value quoted or not.
var logAttr = regexp.MustCompile(`(\w+)=("(?:[^"\\]|\\.)*"|\S+)`)

// parseTransformations reads the input changes from a run's log.
func parseTransformations(log []byte) []Transformation {
	var out []Transformation
	for line := range strings.Lines(string(log)) {
		if !strings.Contains(line, transformedLog) {
			continue
		}
		var t Transformation
		for _, m := range logAttr.FindAllStringSubmatch(line, -1) {
			v := m[2]
			if u, err := strconv.Unquote(v); err == nil {
				v = u
			}
			switch m[1] {
			case "kind":
				t.Kind = v
			case "model":
				t.Model = v
			case "removed":
				t.Removed, _ = strconv.Atoi(v)
			case "changes":
				t.Changes = v
			}
		}
		t.Counts = parseCounts(t.Changes)
		out = append(out, t)
	}

	return out
}

// budget bounds a run's model calls, over every start of the run: the
// count is kept in a file.
type budget struct {
	mu   sync.Mutex
	path string
	max  int
}

// errBudget means the run's calls are spent.
var errBudget = errors.New("the run's model calls are spent")

func (b *budget) take() error {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	data, _ := os.ReadFile(b.path)
	n, _ := strconv.Atoi(strings.TrimSpace(string(data)))
	if n >= b.max {
		return fmt.Errorf("%w (%d of %d)", errBudget, n, b.max)
	}

	return os.WriteFile(b.path, []byte(strconv.Itoa(n+1)), 0o600)
}

func (b *budget) used() int {
	if b == nil {
		return 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	data, _ := os.ReadFile(b.path)
	n, _ := strconv.Atoi(strings.TrimSpace(string(data)))

	return n
}

// copyFile copies a file, making the folder it goes in.
func copyFile(from, to string) error {
	data, err := os.ReadFile(from)
	if err != nil {
		return fmt.Errorf("failed to read %s: %w", filepath.Base(from), err)
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
		return fmt.Errorf("failed to make %s: %w", filepath.Dir(to), err)
	}
	if err := os.WriteFile(to, data, 0o600); err != nil {
		return fmt.Errorf("failed to write %s: %w", filepath.Base(to), err)
	}

	return nil
}
