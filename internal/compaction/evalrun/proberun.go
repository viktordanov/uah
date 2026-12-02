package evalrun

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/viktordanov/uah/internal/compaction"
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
	Text     string  `json:"text"`
	Usage    Tokens  `json:"usage"`
	Seconds  float64 `json:"seconds"`
	// Requests are the run's model responses, and Compactions its
	// compactions: a valid probe run has one and none.
	Requests    int `json:"requests"`
	Compactions int `json:"compactions"`
	// Expected is the estimate of the request the run should send.
	Expected int64  `json:"expected"`
	Error    string `json:"error,omitempty"`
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

// Valid reports whether the run answered with one request and no
// compaction.
func (a Answer) Valid() bool { return a.Error == "" && a.Requests == 1 && a.Compactions == 0 }

// Run runs one probe on the cut in work, which it fills and leaves.
func (e Exec) Run(ctx context.Context, lab, work string, c ProbeCut, rec *compaction.Record, probe string) (Answer, error) {
	state, ws := filepath.Join(work, "state"), filepath.Join(work, "workspace")
	for _, d := range []string{state, ws} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return Answer{}, fmt.Errorf("failed to make %s: %w", d, err)
		}
	}
	args := []string{"exec", "--config", e.Config, "--state-dir", state}
	if c.Kind != kindEmpty {
		if err := WriteProbeSession(lab, state, c, rec); err != nil {
			return Answer{}, err
		}
		args = append(args, "--session", c.Session)
	}
	args = append(args, "--tools", "", "--sandbox", "read-only", "-C", ws, "-m", e.Model, "-e", e.Effort, "--json", "--max-attempts", "1")
	if e.BaseURL != "" {
		args = append(args, "--base-url", e.BaseURL)
	}
	args = append(args, probe)
	timeout := e.Timeout
	if timeout == 0 {
		timeout = 20 * time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, e.Bin, args...)
	cmd.Dir = ws
	cmd.Env = append(os.Environ(), e.Env...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	start := time.Now()
	runErr := cmd.Run()
	a := parseStream(stdout.Bytes())
	a.Seconds = time.Since(start).Seconds()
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

// streamEvent is the part of a `uah exec --json` event a probe reads.
type streamEvent struct {
	Type    string `json:"type"`
	Text    string `json:"text"`
	Final   bool   `json:"final"`
	Message string `json:"message"`
	Detail  string `json:"detail"`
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
		case "assistant_message":
			last = e.Text
			if e.Final {
				a.Text = e.Text
			}
		case "error", "runner_error", "run_failed":
			a.Error = strings.TrimSpace(e.Message + " " + e.Detail)
		}
	}
	if a.Text == "" {
		a.Text = last
	}

	return a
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
