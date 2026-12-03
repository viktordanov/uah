package evalrun

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/klauspost/compress/zstd"
	"github.com/viktordanov/uah-core/harness/llm"

	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/engine/embedded"
)

// FakeModel is a loopback Responses endpoint for V1: it keeps each request
// body and answers with a short final message, or with a compaction item
// when the input ends with Codex's trigger. Nothing leaves the machine.
type FakeModel struct {
	URL    string
	server *http.Server

	mu     sync.Mutex
	bodies [][]byte
	n      int
}

// StartFakeModel starts the endpoint on a loopback port.
func StartFakeModel(ctx context.Context) (*FakeModel, error) {
	ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("failed to listen: %w", err)
	}
	f := &FakeModel{URL: "http://" + ln.Addr().String()}
	f.server = &http.Server{Handler: http.HandlerFunc(f.serve), ReadHeaderTimeout: time.Minute}
	go func() { _ = f.server.Serve(ln) }()

	return f, nil
}

// Close stops the endpoint.
func (f *FakeModel) Close() { _ = f.server.Close() }

// Bodies are the request bodies so far, decompressed; Reset forgets them.
func (f *FakeModel) Bodies() [][]byte {
	f.mu.Lock()
	defer f.mu.Unlock()

	return slices.Clone(f.bodies)
}

// Reset forgets the bodies so far.
func (f *FakeModel) Reset() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.bodies = nil
}

func (f *FakeModel) serve(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Upgrade") != "" {
		// No WebSocket here: the client sends its turn requests over HTTP.
		http.Error(w, "no WebSocket", http.StatusUpgradeRequired)

		return
	}
	if !strings.HasSuffix(r.URL.Path, "/responses") || r.Method != http.MethodPost {
		http.NotFound(w, r)

		return
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)

		return
	}
	if r.Header.Get("Content-Encoding") == "zstd" {
		d, err := zstd.NewReader(nil)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)

			return
		}
		body, err = d.DecodeAll(body, nil)
		d.Close()
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)

			return
		}
	}
	f.mu.Lock()
	f.bodies = append(f.bodies, body)
	f.n++
	n := f.n
	f.mu.Unlock()
	item := map[string]any{
		"id": fmt.Sprintf("msg-%d", n), keyType: typeMessage, "role": "assistant", "status": "completed", "phase": "final_answer",
		"content": []any{map[string]any{keyType: "output_text", "text": "ok", "annotations": []any{}}},
	}
	if input := inputOf(body); len(input) > 0 && itemType(input[len(input)-1]) == "compaction_trigger" {
		item = map[string]any{"id": fmt.Sprintf("cmp-%d", n), keyType: "compaction", "encrypted_content": fmt.Sprintf("FAKE-%d", n)}
	}
	event, err := json.Marshal(map[string]any{keyType: "response.completed", "response": map[string]any{
		"id": fmt.Sprintf("resp-%d", n), "object": "response", "status": "completed", "output": []any{item},
		"usage": map[string]any{"input_tokens": 100, "output_tokens": 10, "total_tokens": 110},
	}})
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)

		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	_, _ = fmt.Fprintf(w, "data: %s\n\n", event)
}

// typeMessage is a message item's type, and keyType the key that names an
// item's or an event's type.
const (
	typeMessage      = "message"
	typeConfigUpdate = "configuration_update"
	keyType          = "type"
)

// FakeCodexEnv is the environment that makes the openai-codex client
// accept the fake endpoint: a made-up access token, never a real login.
func FakeCodexEnv(codexHome string) []string {
	claims := `{"exp":` + strconv.FormatInt(time.Now().Add(24*time.Hour).Unix(), 10) + `,"https://api.openai.com/auth":{"chatgpt_account_id":"lab"}}`

	return []string{
		"OPENAI_CODEX_ACCESS_TOKEN=x." + base64.RawURLEncoding.EncodeToString([]byte(claims)) + ".y",
		"CODEX_HOME=" + codexHome,
	}
}

// envFunc is getenv over KEY=value pairs.
func envFunc(env []string) func(string) string {
	m := map[string]string{}
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok {
			m[k] = v
		}
	}

	return func(k string) string { return m[k] }
}

// inputOf is a request body's input items.
func inputOf(body []byte) []json.RawMessage {
	var req struct {
		Input []json.RawMessage `json:"input"`
	}
	_ = json.Unmarshal(body, &req)

	return req.Input
}

// instructionsOf is a request body's instructions.
func instructionsOf(body []byte) string {
	var req struct {
		Instructions string `json:"instructions"`
	}
	_ = json.Unmarshal(body, &req)

	return req.Instructions
}

func itemType(raw json.RawMessage) string {
	var head struct {
		Type string `json:"type"`
		Role string `json:"role"`
	}
	_ = json.Unmarshal(raw, &head)
	if head.Type == "" && head.Role != "" {
		return typeMessage
	}

	return head.Type
}

func itemRole(raw json.RawMessage) string {
	var head struct {
		Role string `json:"role"`
	}
	_ = json.Unmarshal(raw, &head)

	return head.Role
}

// V1Result is one strategy's check at a cut: whether the request the
// probe run sent is the expected view. Numbers and item types only.
type V1Result struct {
	Cut      string `json:"cut"`
	Strategy string `json:"strategy"`
	// Requests and Compactions are the run's; a valid run has one and none.
	Requests    int `json:"requests"`
	Compactions int `json:"compactions"`
	// Sent and Expected count the input items, the system message and the
	// configuration updates left out; Updates counts those updates in each.
	Sent            int `json:"sent"`
	Expected        int `json:"expected"`
	SentUpdates     int `json:"sent_updates"`
	ExpectedUpdates int `json:"expected_updates"`
	// Mismatch is the first input item that differs (-1: none), with the
	// types there.
	Mismatch     int    `json:"mismatch"`
	MismatchWhat string `json:"mismatch_what,omitempty"`
	// SameInstructions compares the system prompts; they differ by the
	// workspace and the date, which no strategy controls.
	SameInstructions     bool `json:"same_instructions"`
	SentInstructions     int  `json:"sent_instructions_bytes"`
	ExpectedInstructions int  `json:"expected_instructions_bytes"`
	// Model, Effort, Tier and Tools are the sent request's: the plan's
	// model and effort, the default tier, and no tool, hosted ones too.
	Model  string `json:"model"`
	Effort string `json:"effort"`
	Tier   string `json:"tier,omitempty"`
	Tools  int    `json:"tools"`
	// Effective is the effort the model reasons at: the last
	// configuration update's when the request carries updates (a model
	// that takes them, such as gpt-6-astra), else the request's.
	Effective string `json:"effective_effort"`
	// Settings says whether the model is the cut's and the effort the
	// plan's, or set by the session's own updates.
	Settings bool   `json:"settings"`
	Error    string `json:"error,omitempty"`
}

// OK reports whether the run sent exactly the expected view.
func (v V1Result) OK() bool {
	return v.Error == "" && v.Requests == 1 && v.Compactions == 0 && v.Mismatch == -1 && v.Sent == v.Expected && v.Tools == 0 && v.Settings
}

// sentSettings reads a request body's model, effort, tier and tools.
func sentSettings(body []byte, v *V1Result) {
	var req struct {
		Model     string `json:"model"`
		Reasoning struct {
			Effort string `json:"effort"`
		} `json:"reasoning"`
		Tier  string            `json:"service_tier"`
		Tools []json.RawMessage `json:"tools"`
	}
	_ = json.Unmarshal(body, &req)
	v.Model, v.Effort, v.Tier, v.Tools = req.Model, req.Reasoning.Effort, req.Tier, len(req.Tools)
	v.Effective = v.Effort
	for _, it := range inputOf(body) {
		var u struct {
			Type      string `json:"type"`
			Reasoning struct {
				Effort string `json:"effort"`
			} `json:"reasoning"`
		}
		if json.Unmarshal(it, &u) == nil && u.Type == typeConfigUpdate && u.Reasoning.Effort != "" {
			v.Effective = u.Reasoning.Effort
		}
	}
}

// expectedBody encodes the expected view as the openai-codex client sends
// it, through the fake endpoint.
func expectedBody(ctx context.Context, f *FakeModel, env []string, model string, effort llm.ReasoningEffort, view []llm.Item) ([]byte, error) {
	var client embedded.Client
	for _, p := range embedded.DefaultProviders() {
		if p.Name == "openai-codex" {
			c, err := p.NewClient(embedded.ClientConfig{BaseURL: f.URL, MaxAttempts: 1, Getenv: envFunc(env)})
			if err != nil {
				return nil, err
			}
			client = c
		}
	}
	if client == nil {
		return nil, errors.New("no openai-codex provider")
	}
	defer client.Close()
	f.Reset()
	// A session gives the model its pasted images as ViewImage calls, from
	// its own image store, which the lab does not have (statePath).
	req := embedded.WithPastedImages(llm.Request{Model: llm.Model{ID: model, ReasoningEffort: effort}, Input: view}, "/lab/state")
	if _, err := client.Respond(ctx, req, llm.RequestOptions{}); err != nil {
		return nil, fmt.Errorf("failed to encode the expected view: %w", err)
	}
	bodies := f.Bodies()
	if len(bodies) != 1 {
		return nil, fmt.Errorf("the encoding sent %d requests", len(bodies))
	}

	return bodies[0], nil
}

// compareBodies compares the input items of a probe run's request with the
// expected one's: the system message apart, the configuration updates left
// out and counted, and a remote compaction's placeholder standing for its
// item.
func compareBodies(sent, want []byte, rec *compaction.Record) V1Result {
	v := V1Result{Mismatch: -1}
	split := func(body []byte) (string, []json.RawMessage, int) {
		system, updates := instructionsOf(body), 0
		var items []json.RawMessage
		for _, it := range inputOf(body) {
			switch {
			case itemType(it) == typeConfigUpdate:
				updates++
			case itemRole(it) == "system":
				system += textOf(it)
			default:
				items = append(items, it)
			}
		}

		return system, items, updates
	}
	sys1, got, u1 := split(sent)
	sys2, exp, u2 := split(want)
	v.Sent, v.Expected, v.SentUpdates, v.ExpectedUpdates = len(got), len(exp), u1, u2
	v.SameInstructions, v.SentInstructions, v.ExpectedInstructions = sys1 == sys2, len(sys1), len(sys2)
	marker := ""
	if rec != nil && len(rec.Remote) > 0 {
		marker = compaction.RemoteMarker(*rec)
	}
	for i := range min(len(got), len(exp)) {
		e := exp[i]
		if marker != "" && bytes.Contains(e, []byte(marker)) {
			e = rec.Remote
		}
		if !sameJSON(got[i], e) {
			v.Mismatch = i
			v.MismatchWhat = fmt.Sprintf("sent %s/%s, expected %s/%s%s", itemType(got[i]), itemRole(got[i]), itemType(e), itemRole(e), differingKeys(got[i], e))

			return v
		}
	}
	if len(got) != len(exp) {
		v.Mismatch = min(len(got), len(exp))
		v.MismatchWhat = "the item counts differ"
	}

	return v
}

// textOf is a message item's text.
func textOf(raw json.RawMessage) string {
	var m struct {
		Content json.RawMessage `json:"content"`
	}
	_ = json.Unmarshal(raw, &m)
	var s string
	if json.Unmarshal(m.Content, &s) == nil {
		return s
	}
	var parts []struct {
		Text string `json:"text"`
	}
	_ = json.Unmarshal(m.Content, &parts)
	var b strings.Builder
	for _, p := range parts {
		b.WriteString(p.Text)
	}

	return b.String()
}

// sameJSON compares two JSON values whatever their key order, and with
// the image store paths made the same: the expected view was captured in
// another state directory than the probe run's (statePath).
func sameJSON(a, b json.RawMessage) bool {
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return bytes.Equal(a, b)
	}
	p, err := json.Marshal(x)
	if err != nil {
		return false
	}
	q, err := json.Marshal(y)

	return err == nil && bytes.Equal(withoutStatePaths(p), withoutStatePaths(q))
}

// V1Options are what V1 needs besides the plan.
type V1Options struct {
	PrepareOptions

	// Exec runs the probes; RunV1 points it at the fake endpoint.
	Exec Exec
	// Work is where each probe run's copy goes, and Logs where a failed
	// run's output is kept ("": dropped).
	Work, Logs string
	// SummaryRoot holds the summary caches, one folder per model ("": the
	// Summaries given).
	SummaryRoot string
	// Saved, when set, gives a session's cuts as a probe run prepared
	// them, with real summaries; false prepares them here, offline.
	Saved func(ctx context.Context, id string) (Prepared, bool, error)
}

// RunV1 is validity check V1, offline: for each session and cut of the
// plan, each strategy's probe run goes to a fake endpoint, and the request
// it sends is compared with the expected view, Apply of the record to the
// history up to the cut, then the probe. The cuts are the run's when it
// prepared them (Saved); else they are prepared here with summaries from
// the cache or a stub, and S2's item from the fake endpoint. No model is
// called.
func RunV1(ctx context.Context, plan Plan, opts V1Options) ([]V1Result, error) {
	f, err := StartFakeModel(ctx)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	env := FakeCodexEnv(opts.Work)
	opts.Exec.BaseURL, opts.Exec.Env = f.URL, append(slices.Clone(opts.Exec.Env), env...)
	probe := Probes[ProbeGoal]
	var out []V1Result
	var remotes []*embedded.LabRemote
	defer func() {
		for _, r := range remotes {
			_ = r.Close()
		}
	}()
	for _, s := range plan.Sessions {
		id, err := FindSession(opts.Lab, s)
		if err != nil {
			return out, err
		}
		model := plan.modelFor(opts.Lab, id)
		remote, err := embedded.NewLabRemote("openai-codex", f.URL, model, llm.ReasoningEffort(plan.Effort), "uah-compaction-v1", envFunc(env))
		if err != nil {
			return out, err
		}
		remotes = append(remotes, remote)
		opts.Remote = remote.For
		if opts.SummaryRoot != "" {
			dir := filepath.Join(opts.SummaryRoot, model)
			opts.Summaries = &Summaries{Dir: dir}
			opts.Prompted = func(prompt string) *Summaries { return &Summaries{Dir: dir, Prompt: prompt} }
		}
		prep, saved := Prepared{}, false
		if opts.Saved != nil {
			if prep, saved, err = opts.Saved(ctx, id); err != nil {
				return out, err
			}
		}
		if !saved {
			if prep, err = Prepare(ctx, plan, id, opts.PrepareOptions); err != nil {
				return out, err
			}
		}
		for _, c := range prep.Cuts {
			if c.Skipped != "" {
				out = append(out, V1Result{Cut: c.Name, Strategy: c.Strategy, Mismatch: -1, Error: "skipped: " + c.Skipped})

				continue
			}
			v, err := v1Cut(ctx, f, opts, env, prep, c, probe, plan)
			if err != nil {
				return out, err
			}
			out = append(out, v)
		}
	}

	return out, nil
}

func v1Cut(ctx context.Context, f *FakeModel, opts V1Options, env []string, prep Prepared, c ProbeCut, probe string, plan Plan) (V1Result, error) {
	var rec *compaction.Record
	if r, ok := prep.Records[c.Name]; ok {
		rec = &r
	}
	work, err := os.MkdirTemp(opts.Work, "v1-")
	if err != nil {
		return V1Result{}, fmt.Errorf("failed to make a work directory: %w", err)
	}
	defer os.RemoveAll(work)
	f.Reset()
	a, err := opts.Exec.Run(ctx, opts.Lab, work, c, rec, probe)
	if err != nil {
		return V1Result{}, err
	}
	if a.Error != "" && opts.Logs != "" {
		for _, log := range []string{"stdout.log", "stderr.log"} {
			_ = os.Rename(filepath.Join(work, log), filepath.Join(opts.Logs, "v1-"+c.Name+"."+log))
		}
	}
	bodies := f.Bodies()
	v := V1Result{Cut: c.Name, Strategy: c.Strategy, Mismatch: -1}
	if len(bodies) == 0 {
		v.Error = "the probe run sent no request: " + a.Error
		v.Requests, v.Compactions = a.Requests, a.Compactions

		return v, nil
	}
	sent := bodies[len(bodies)-1]
	if c.Kind == kindEmpty {
		v = emptyCheck(sent, probe)
	} else {
		view, err := expectedView(prep.History, c, rec, probe)
		if err != nil {
			return V1Result{}, err
		}
		want, err := expectedBody(ctx, f, env, c.Model, llm.ReasoningEffort(plan.Effort), view)
		if err != nil {
			return V1Result{}, err
		}
		v = compareBodies(sent, want, rec)
	}
	v.Cut, v.Strategy = c.Name, c.Strategy
	v.Requests, v.Compactions, v.Error = len(bodies), a.Compactions, a.Error
	sentSettings(sent, &v)
	v.Settings = v.Model == c.Model && (v.Effective == plan.Effort || v.SentUpdates > 0)

	return v, nil
}

// emptyCheck checks S00's request: the probe is its only user message, and
// it has no tool call.
func emptyCheck(sent []byte, probe string) V1Result {
	v := V1Result{Mismatch: -1}
	var users []string
	var system strings.Builder
	system.WriteString(instructionsOf(sent))
	for i, it := range inputOf(sent) {
		switch {
		case itemType(it) == typeConfigUpdate:
			v.SentUpdates++

			continue
		case itemRole(it) == "system":
			system.WriteString(textOf(it))

			continue
		case itemRole(it) == "user":
			users = append(users, textOf(it))
		case itemType(it) != typeMessage && v.Mismatch < 0:
			v.Mismatch, v.MismatchWhat = i, "an empty session sent a "+itemType(it)
		}
		v.Sent++
	}
	v.Expected = v.Sent
	v.SentInstructions = system.Len()
	if len(users) != 1 || users[0] != probe {
		v.Mismatch, v.MismatchWhat = len(users), fmt.Sprintf("%d user messages, the probe only expected", len(users))
	}

	return v
}

// differingKeys names the top-level fields two items differ in, with each
// value's length: their names and sizes only, never their content.
func differingKeys(a, b json.RawMessage) string {
	var x, y map[string]json.RawMessage
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return ""
	}
	var out []string
	for _, k := range slices.Sorted(maps.Keys(x)) {
		if !sameJSON(x[k], y[k]) {
			out = append(out, fmt.Sprintf("%s (%d against %d bytes)", k, len(x[k]), len(y[k])))
		}
	}
	for _, k := range slices.Sorted(maps.Keys(y)) {
		if _, ok := x[k]; !ok {
			out = append(out, k+" (only expected)")
		}
	}
	if len(out) == 0 {
		return ""
	}

	return "; fields " + strings.Join(out, ", ")
}
