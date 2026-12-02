// Command compactprobe sends compacted request shapes to a live model and
// keeps the raw HTTP responses, to see how the provider treats them: a tool
// output rewritten in place, a call and its output deleted, old reasoning
// dropped, every old output stubbed, and a call with no output. It is
// experiment E1 of docs/design/compaction-strategies.md.
//
// It makes real model calls (about 11). Build the history, add a turn
// with reasoning, then send the variants:
//
//	go run ./tools/compactprobe -phase build
//	go run ./tools/compactprobe -phase extend -effort high
//	go run ./tools/compactprobe -phase probe
package main

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/klauspost/compress/zstd"
	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah-core/harness/llm/clients/openaicodex"

	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/engine/embedded"
	"github.com/viktordanov/uah/internal/llmcall"
)

const (
	provider = "openai-codex"
	cacheKey = "uah-compactprobe-e1"
	toolName = "read_station_log"
	// next is the cheap user message every probe ends with.
	next = "Reply with just OK."
)

// turns are the build's user messages: each makes the model call the tool,
// the first twice in a row, as the second station is named only in the
// first station's log.
var turns = []string{
	"Read the log of station north with " + toolName + ". Its last line names a backup station: read that station's log too, " +
		"then tell me which of the two stations had the highest single reading, its value and its time, and whether the two stations' " +
		"readings at 12:00 differ by more than 5. Call the tool once at a time.",
	"Now read station east the same way and tell me whether its highest reading beats the earlier winner, and by how much.",
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "compactprobe:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	home, _ := os.UserHomeDir()
	fs := flag.NewFlagSet("compactprobe", flag.ContinueOnError)
	phase := fs.String("phase", "", "build (the history), extend (one more turn, one request) or probe (the variants)")
	model := fs.String("model", "gpt-6.2-astra", "the model")
	effort := fs.String("effort", "medium", "the reasoning effort")
	dir := fs.String("dir", filepath.Join(home, ".uah", "cache", "compaction-lab", "e1"), "where the raw exchanges go")
	limit := fs.Int("max", 12, "the most requests sent upstream, over every run in dir")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := os.MkdirAll(*dir, 0o700); err != nil {
		return fmt.Errorf("failed to make %s: %w", *dir, err)
	}
	p, err := startProxy(*dir, *limit)
	if err != nil {
		return err
	}
	defer p.close()
	adapter, closeClient, err := client(p.url)
	if err != nil {
		return err
	}
	defer func() { _ = closeClient() }()
	r := runner{adapter: adapter, proxy: p, dir: *dir, model: *model, effort: llm.ReasoningEffort(*effort)}
	switch *phase {
	case "build":
		return r.build()
	case "extend":
		return r.extend()
	case "probe":
		return r.probe()
	default:
		return errors.New("-phase must be build, extend or probe")
	}
}

// client is uah's own openai-codex client, with its login, aimed at the
// loopback proxy.
func client(base string) (llm.Adapter, func() error, error) {
	for _, p := range embedded.DefaultProviders() {
		if p.Name == provider {
			c, err := p.NewClient(embedded.ClientConfig{BaseURL: base, MaxAttempts: 1, Getenv: os.Getenv})
			if err != nil {
				return nil, nil, fmt.Errorf("failed to make the %s client: %w", provider, err)
			}

			return c, c.Close, nil
		}
	}

	return nil, nil, fmt.Errorf("no provider %s", provider)
}

type runner struct {
	adapter llm.Adapter
	proxy   *proxy
	dir     string
	model   string
	effort  llm.ReasoningEffort
}

func (r runner) call(label string, input []llm.Item) (llmcall.Result, error) {
	r.proxy.label(label)

	return llmcall.Call(context.Background(), r.adapter, llmcall.Request{
		Model: r.model, Effort: r.effort, Input: input, CacheKey: cacheKey, NoDeadline: true, Tools: []llm.Tool{tool()},
	})
}

// build runs the two turns, running each tool call, and saves the history
// after each step. It goes on from a saved history, so a run stopped by the
// request limit can be resumed.
func (r runner) build() error {
	path := filepath.Join(r.dir, "history.json")
	history, _ := load(path)
	users := 0
	for _, item := range history {
		if m, ok := item.Data.(llm.Message); ok && m.Role == llm.RoleUser {
			users++
		}
	}
	for t, text := range turns {
		if t >= users {
			history = append(history, llmcall.Message(llm.RoleUser, text))
		}
		for t >= users-1 {
			last := history[len(history)-1]
			if m, ok := last.Data.(llm.Message); ok && m.Role == llm.RoleAssistant {
				break
			}
			if _, ok := last.Data.(llm.ToolCall); !ok {
				res, err := r.call(fmt.Sprintf("build-t%d", t+1), history)
				if err != nil && !errors.Is(err, llmcall.ErrNoText) {
					return fmt.Errorf("failed request: %w", err)
				}
				history = append(history, res.Output...)
				if len(res.Calls) == 0 {
					if err := save(path, history); err != nil {
						return err
					}

					break
				}
			}
			history = runCalls(history)
			if err := save(path, history); err != nil {
				return err
			}
		}
	}
	fmt.Println(describe(history))

	return save(path, history)
}

// extend adds a turn that asks for reasoning over the logs already read,
// in one request, so the history has a reasoning item after every tool
// output. A call the model makes anyway gets its output, without another
// request.
func (r runner) extend() error {
	path := filepath.Join(r.dir, "history.json")
	history, err := load(path)
	if err != nil {
		return err
	}
	if err := save(filepath.Join(r.dir, "history-base.json"), history); err != nil {
		return err
	}
	history = append(history, llmcall.Message(llm.RoleUser, reasoningTurn))
	res, err := r.call("extend-t3", history)
	if err != nil && !errors.Is(err, llmcall.ErrNoText) {
		return fmt.Errorf("failed request: %w", err)
	}
	history = runCalls(append(history, res.Output...))
	fmt.Println(describe(history), "reasoning tokens:", res.Usage.ReasoningTokens)

	return save(path, history)
}

// reasoningTurn asks for exact arithmetic over the three logs, which takes
// reasoning, without the tool.
const reasoningTurn = "Do not call the tool again. Using only the three logs above, compute for each station the exact sum of its readings " +
	"from 09:00 to 11:00 inclusive and the largest rise between two consecutive readings with its time. Then rank the stations by that sum."

// runCalls appends an output for each call at the end of history.
func runCalls(history []llm.Item) []llm.Item {
	i := len(history)
	for i > 0 && history[i-1].Type != llm.ItemMessage && history[i-1].Type != llm.ItemToolResult {
		i--
	}
	for _, item := range history[i:] {
		if c, ok := item.Data.(llm.ToolCall); ok {
			history = append(history, llm.Item{Type: llm.ItemToolResult, Data: llm.ToolResult{
				CallID: c.CallID, Output: []llm.ToolResultOutput{{Kind: llm.ToolResultText, Value: stationLog(c.Arguments)}},
			}})
		}
	}

	return history
}

func load(path string) ([]llm.Item, error) {
	var history []llm.Item
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("failed to read the history: %w", err)
	}
	if err := json.Unmarshal(data, &history); err != nil {
		return nil, fmt.Errorf("failed to parse the history: %w", err)
	}

	return history, nil
}

// probe sends each variant of the saved history with the same last user
// message, and writes the reported usage of each next to the raw files.
func (r runner) probe() error {
	history, err := load(filepath.Join(r.dir, "history.json"))
	if err != nil {
		return err
	}
	var calls []string
	for _, item := range history {
		if c, ok := item.Data.(llm.ToolCall); ok {
			calls = append(calls, c.CallID)
		}
	}
	if len(calls) == 0 {
		return errors.New("the history has no tool call")
	}
	first := calls[0]
	variants := []struct {
		name  string
		items []llm.Item
	}{
		{"c1-control", history},
		// Every output stubbed in place, all before the reasoning item:
		// the H1 shape (b) and the edit in place (c) at once.
		{"c2-edit-in-place-h1", compaction.Elide(history, calls)},
		{"c3-delete-pairs", drop(history, func(i llm.Item) bool { return slices.Contains(calls, callID(i)) })},
		{"a-no-reasoning", drop(history, func(i llm.Item) bool { return i.Type == llm.ItemReasoning })},
		{"b-call-without-output", drop(history, func(i llm.Item) bool { return i.Type == llm.ItemToolResult && callID(i) == first })},
	}
	for _, v := range variants {
		input := append(slices.Clip(v.items), llmcall.Message(llm.RoleUser, next))
		res, err := r.call(v.name, input)
		line := fmt.Sprintf("%-22s items=%-3d %s", v.name, len(input), describe(v.items))
		if err != nil {
			line += " error=" + err.Error()
		} else {
			u := res.Usage
			line += fmt.Sprintf(" input=%d cached=%d output=%d reasoning=%d", u.InputTokens, u.CachedInputTokens, u.OutputTokens, u.ReasoningTokens)
		}
		fmt.Println(line)
		if err := appendLine(filepath.Join(r.dir, "probe.txt"), line); err != nil {
			return err
		}
	}

	return nil
}

func callID(i llm.Item) string {
	switch d := i.Data.(type) {
	case llm.ToolCall:
		return d.CallID
	case llm.ToolResult:
		return d.CallID
	}

	return ""
}

func drop(items []llm.Item, out func(llm.Item) bool) []llm.Item {
	return slices.DeleteFunc(slices.Clone(items), out)
}

// describe counts the items by type, in order, as "u r c o r c o r m".
func describe(items []llm.Item) string {
	var b strings.Builder
	for _, i := range items {
		switch d := i.Data.(type) {
		case llm.Message:
			b.WriteString(string(d.Role[:1]))
		case llm.Reasoning:
			b.WriteString("R")
		case llm.ToolCall:
			b.WriteString("C")
		case llm.ToolResult:
			b.WriteString("O")
		}
	}

	return "shape=" + b.String()
}

func tool() llm.Tool {
	return llm.Tool{
		Type: llm.ToolFunction, Name: toolName,
		Description: "Returns a weather station's temperature log for today: one reading every 10 minutes, and the station's backup on the last line.",
		Parameters: map[string]any{
			"type":                 "object",
			"properties":           map[string]any{"station": map[string]any{"type": "string"}},
			"required":             []string{"station"},
			"additionalProperties": false,
		},
	}
}

// stationLog is a made-up log for the station the arguments name: the same
// readings every run.
func stationLog(arguments string) string {
	station := compaction.Argument(arguments, "station")
	if station == "" {
		station = "unknown"
	}
	backup := map[string]string{"north": "west"}[station]
	if backup == "" {
		backup = "none"
	}
	seed := uint32(len(station)*7919 + int(station[0]))
	var b strings.Builder
	fmt.Fprintf(&b, "station %s, readings in degrees C\n", station)
	for m := 6 * 60; m <= 20*60; m += 10 {
		seed = seed*1664525 + 1013904223
		hour := float64(m) / 60
		base := 8 + 14*(1-((hour-14)*(hour-14))/64)
		fmt.Fprintf(&b, "%02d:%02d %.1f\n", m/60, m%60, base+float64(seed>>24)/64)
	}
	fmt.Fprintf(&b, "backup: %s\n", backup)

	return b.String()
}

func save(path string, items []llm.Item) error {
	data, err := json.Marshal(items, jsontext.WithIndent("  "))
	if err != nil {
		return fmt.Errorf("failed to encode the history: %w", err)
	}

	return os.WriteFile(path, data, 0o600)
}

func appendLine(path, line string) error {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(f, line)

	return errors.Join(err, f.Close())
}

// proxy forwards the client's requests to the ChatGPT backend and keeps
// each exchange: the request body (decompressed), the response headers
// (without cookies), and the raw response body. It never writes a request
// header, so the login's token stays in memory. It refuses requests over
// the limit without sending them.
type proxy struct {
	url    string
	server *http.Server
	dir    string
	limit  int

	mu   sync.Mutex
	name string
}

var countFile = "requests.count"

func startProxy(dir string, limit int) (*proxy, error) {
	target, err := url.Parse(openaicodex.BaseURL)
	if err != nil {
		return nil, err
	}
	ln, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("failed to listen: %w", err)
	}
	p := &proxy{url: "http://" + ln.Addr().String(), dir: dir, limit: limit}
	rp := &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(target)
			r.Out.Header.Del("Accept-Encoding") // keep the response body readable
		},
		// The backend sends its stream without a Content-Type through the
		// proxy, and the client frames events only for text/event-stream.
		ModifyResponse: func(resp *http.Response) error {
			if resp.Header.Get("Content-Type") == "" && resp.StatusCode == http.StatusOK && resp.Request.Header.Get("Accept") == "text/event-stream" {
				resp.Header.Set("Content-Type", "text/event-stream")
			}

			return nil
		},
		FlushInterval: -1,
	}
	p.server = &http.Server{Handler: p.handler(rp)}
	go func() { _ = p.server.Serve(ln) }()

	return p, nil
}

func (p *proxy) label(name string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.name = name
}

func (p *proxy) handler(rp *httputil.ReverseProxy) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		n, err := p.take()
		if err != nil {
			http.Error(w, err.Error(), http.StatusTooManyRequests)

			return
		}
		p.mu.Lock()
		base := filepath.Join(p.dir, fmt.Sprintf("%02d-%s", n, p.name))
		p.mu.Unlock()
		body, _ := io.ReadAll(req.Body)
		req.Body = io.NopCloser(bytes.NewReader(body))
		plain := body
		if req.Header.Get("Content-Encoding") == "zstd" {
			if d, err := zstd.NewReader(nil); err == nil {
				plain, _ = d.DecodeAll(body, nil)
				d.Close()
			}
		}
		_ = os.WriteFile(base+".req.json", plain, 0o600)
		rec := &recorder{ResponseWriter: w}
		rp.ServeHTTP(rec, req)
		h := w.Header().Clone()
		h.Del("Set-Cookie")
		h.Del("X-Codex-Turn-State")
		meta, _ := json.Marshal(map[string]any{"status": rec.status, "header": h}, jsontext.WithIndent("  "))
		_ = os.WriteFile(base+".resp.headers.json", meta, 0o600)
		_ = os.WriteFile(base+".resp.body", rec.body.Bytes(), 0o600)
		_ = os.WriteFile(base+".summary.json", summarize(rec.body.Bytes()), 0o600)
	})
}

// take counts a request against the limit, over every run in the folder.
func (p *proxy) take() (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	path := filepath.Join(p.dir, countFile)
	data, _ := os.ReadFile(path)
	n, _ := strconv.Atoi(strings.TrimSpace(string(data)))
	if n >= p.limit {
		return 0, fmt.Errorf("compactprobe: the limit of %d requests is spent", p.limit)
	}
	n++

	return n, os.WriteFile(path, []byte(strconv.Itoa(n)), 0o600)
}

func (p *proxy) close() { _ = p.server.Close() }

type recorder struct {
	http.ResponseWriter

	status int
	body   bytes.Buffer
}

func (r *recorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

func (r *recorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	r.body.Write(b)

	return r.ResponseWriter.Write(b)
}

func (r *recorder) Flush() {
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// signs are JSON keys or values that would name a change the server made to
// the input. Only quoted words match, so encrypted content cannot.
var signs = regexp.MustCompile(`"[A-Za-z_.]*(?i:prefix|mismatch|transform|truncat|dropped|elid|discard)[A-Za-z_.]*"`)

// summarize lists a response stream's event types, the keys of its final
// response object, its usage, and every line with a sign.
func summarize(body []byte) []byte {
	var types []string
	var created, final map[string]jsontext.Value
	for line := range strings.Lines(string(body)) {
		data, ok := strings.CutPrefix(strings.TrimSpace(line), "data:")
		if !ok {
			continue
		}
		var ev struct {
			Type     string                    `json:"type"`
			Response map[string]jsontext.Value `json:"response"`
		}
		if json.Unmarshal([]byte(data), &ev) != nil {
			continue
		}
		if !slices.Contains(types, ev.Type) {
			types = append(types, ev.Type)
		}
		if ev.Type == "response.created" {
			created = ev.Response
		}
		if ev.Response != nil && (ev.Type == "response.completed" || ev.Type == "response.failed" || ev.Type == "response.incomplete") {
			final = ev.Response
		}
	}
	keys := make([]string, 0, len(final))
	for k := range final {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	var hits []string
	for _, m := range signs.FindAllString(string(body), -1) {
		if !slices.Contains(hits, m) {
			hits = append(hits, m)
		}
	}
	pick := func(m map[string]jsontext.Value) map[string]jsontext.Value {
		out := map[string]jsontext.Value{}
		for _, k := range []string{"input_transformations", "reasoning", "truncation", "status", "error", "incomplete_details"} {
			out[k] = m[k]
		}

		return out
	}
	out, _ := json.Marshal(map[string]any{
		"events": types, "response_keys": keys, "created": pick(created), "completed": pick(final),
		"usage": final["usage"], "output_types": outputTypes(final["output"]), "signs": hits,
	}, jsontext.WithIndent("  "))

	return out
}

// outputTypes lists the types of a response's output items.
func outputTypes(output jsontext.Value) []string {
	var items []struct {
		Type string `json:"type"`
	}
	_ = json.Unmarshal(output, &items)
	types := make([]string, 0, len(items))
	for _, i := range items {
		types = append(types, i.Type)
	}

	return types
}
