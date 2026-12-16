package embedded_test

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/app"
	"github.com/viktordanov/uah/internal/engine/embedded"
	"github.com/viktordanov/uah/internal/home"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/internal/store"
	"github.com/viktordanov/uah/internal/tui/bubble"
	"github.com/viktordanov/uah/internal/tui/term"
	"github.com/viktordanov/uah/testing/fakellm"
	"github.com/viktordanov/uah/tools/perf/perf"
)

// BenchmarkResumePaint pairs the first submit after opening a saved
// session with a second turn on the same connection. Setup and cleanup
// are included in ns/op. Use the stage metrics for comparisons. This
// is an in-process reopen with a warm index, a fresh engine, a 30 Hz
// renderer and a scripted 50 ms delay before text. The first four cells
// use about 100 records. The last two use a compacted 10,000-record log
// with and without its checkpoint.
//
//	go test ./internal/engine/embedded -run '^$' -bench '^BenchmarkResumePaint$' -benchtime=30x
func BenchmarkResumePaint(b *testing.B) {
	for _, k := range append([]string{"HOME", "UAH_HOME", "CODEX_HOME", "XDG_CONFIG_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME", "OPENAI_API_KEY", "SHELL"}, home.Variables...) {
		b.Setenv(k, "")
	}
	b.Setenv("OPENAI_CODEX_AUTH_FILE", "")
	b.Setenv("OPENAI_CODEX_ACCESS_TOKEN", "synthetic")
	b.Setenv("OPENAI_CODEX_ACCOUNT_ID", "synthetic")
	tmpl, err := perf.Record(b.Context(), b.TempDir())
	require.NoError(b, err)
	for _, tc := range []paintCase{
		{name: "socket"},
		{name: "delayed", delay: 150 * time.Millisecond},
		{name: "http", httpOnly: true},
		{name: "fallback", fallback: true},
		{name: "checkpoint", compact: true},
		{name: "replay", compact: true, missing: true},
	} {
		b.Run(tc.name, func(b *testing.B) {
			metrics := make(timingSamples)
			for b.Loop() {
				tc.measure(b, tmpl, metrics)
			}
			for name, values := range metrics {
				require.Len(b, values, b.N)
				slices.Sort(values)
				b.ReportMetric(values[len(values)/2], "p50-"+name)
				b.ReportMetric(values[len(values)*95/100], "p95-"+name)
			}
		})
	}
}

type paintCase struct {
	name                                 string
	delay                                time.Duration
	httpOnly, fallback, compact, missing bool
}

type timingSamples map[string][]float64

func (m timingSamples) sample(name string, value float64) {
	m[name] = append(m[name], value)
}

func (m timingSamples) span(name string, start, end time.Time) {
	m.sample(name+"-ms", float64(end.Sub(start))/float64(time.Millisecond))
}

const savedMarker = "TRAILHEAD"

var paintedAnswers = []string{"AMETHYST", "JASPER"}

func (tc paintCase) prepare(b *testing.B, e *perf.Env, tmpl *perf.Template) string {
	b.Helper()
	size := perf.Small
	if tc.compact {
		size = perf.Large
	}
	fx, err := tmpl.Build(e, size)
	require.NoError(b, err)
	s, _, err := e.Open(b.Context(), fx.SessionID, true)
	require.NoError(b, err)
	if tc.compact {
		require.NoError(b, s.Compact())
		e.LLM.Script(fakellm.Reply{Compaction: "PREVIOUS"})
	}
	e.LLM.Script(fakellm.Reply{Text: savedMarker})
	_, err = perf.Turn(s, "Give the short answer.")
	require.NoError(b, err)
	require.NoError(b, s.Close())
	if tc.compact {
		path := filepath.Join(e.Home, "sessions", fx.SessionID+".checkpoint.json")
		require.FileExists(b, path)
		if tc.missing {
			require.NoError(b, os.Remove(path))
		}
	}
	_, err = store.List(b.Context(), e.Home)
	require.NoError(b, err)
	return fx.SessionID
}

// Every cell runs through the same local proxy. Only an upgrade request
// can incur the scripted delay. An HTTP post never pays it.
type timingProxy struct {
	*httptest.Server
	connections, upgrades, posts atomic.Int32
}

func (tc paintCase) serve(b *testing.B, fake *fakellm.Server) *timingProxy {
	b.Helper()
	target, err := url.Parse(fake.URL)
	require.NoError(b, err)
	proxy := httputil.NewSingleHostReverseProxy(target)
	p := &timingProxy{}
	p.Server = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Upgrade") != "" {
			p.upgrades.Add(1)
			time.Sleep(tc.delay)
		} else {
			p.posts.Add(1)
		}
		proxy.ServeHTTP(w, r)
	}))
	p.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			p.connections.Add(1)
		}
	}
	p.Start()
	return p
}

// A marker in the actual headless terminal output proves it was drawn,
// even when the program combined several updates into a single frame.
type paintScreen struct {
	term.Model
	markers   []string
	paint     chan time.Time
	idle      chan struct{}
	completed int
}

func (s *paintScreen) Write(p []byte) (int, error) {
	if len(s.markers) > 0 && bytes.Contains(p, []byte(s.markers[0])) {
		s.paint <- time.Now()
		s.markers = s.markers[1:]
	}
	return len(p), nil
}

func (s *paintScreen) Update(msg term.Msg) (term.Model, term.Cmd) {
	next, cmd := s.Model.Update(msg)
	s.Model = next
	return s, cmd
}

func (s *paintScreen) View() term.View {
	view := s.Model.View()
	if s.completed < len(paintedAnswers) && strings.Contains(view.Content, paintedAnswers[s.completed]) && !strings.Contains(ansi.Strip(view.Content), "esc to interrupt") {
		s.completed++
		s.idle <- struct{}{}
	}
	return view
}

func awaitPaint[T any](b *testing.B, events <-chan T, what string) T {
	b.Helper()
	select {
	case v := <-events:
		return v
	case <-time.After(20 * time.Second):
		b.Fatalf("timed out waiting for %s", what)
		var zero T
		return zero
	}
}

// timedOpen follows cmd/uah's OpenPaged callback. The terminal starts
// drawing while setup, session loading and the first page are in flight.
type timedOpen struct {
	inputs               app.Inputs
	probe                *embedded.ResumeProbe
	start, opened, paged time.Time
	session              *session.Session
	ready                chan error
}

func (o *timedOpen) open(ctx context.Context, id string) (s *session.Session, page session.HistoryPage, err error) {
	defer func() { o.ready <- err }()
	o.start = time.Now()
	o.inputs.SessionRef, o.inputs.Interactive = id, true
	st, err := app.Setup(ctx, o.inputs, io.Discard)
	if err != nil {
		return nil, page, err
	}
	st.Options.Source, st.Options.Interactive, st.Options.Stream = session.SourceTUI, true, true
	e, ok := st.Engine.(*embedded.Engine)
	if !ok {
		return nil, page, fmt.Errorf("unexpected engine %T", st.Engine)
	}
	o.probe = embedded.TraceResume(e)
	s, err = session.Open(context.WithoutCancel(ctx), o.probe, st.Options)
	if err != nil {
		return nil, page, err
	}
	o.session, o.opened = s, time.Now()
	page, err = store.Recent(ctx, st.StateDir, id, bubble.HistoryPageSize)
	o.paged = time.Now()
	if err != nil {
		_ = s.Close()
	}
	return s, page, err
}

func (tc paintCase) measure(b *testing.B, tmpl *perf.Template, m timingSamples) {
	b.Helper()
	e, err := perf.NewEnv(b.TempDir())
	require.NoError(b, err)
	defer func() { e.Close(); require.NoError(b, os.RemoveAll(e.Root)) }()
	id := tc.prepare(b, e, tmpl)
	fake := fakellm.Start()
	defer fake.Close()
	fake.WebSocket = !tc.fallback
	proxy := tc.serve(b, fake)
	defer proxy.Close()

	inputs := app.Inputs{
		StateDir: e.Home, Provider: app.CodexProvider, Model: perf.Model, Effort: perf.Effort,
		Workspace: e.Workspace, BaseURL: proxy.URL, NoInstructions: true, MaxDisk: "5G", LogLevel: "error", Yolo: e.Yolo,
	}
	if tc.httpOnly {
		inputs.ConfigPath = filepath.Join(e.Home, "config.toml")
		require.NoError(b, os.WriteFile(inputs.ConfigPath, []byte("responses_websocket = false\n"), 0o600))
	}
	o := timedOpen{inputs: inputs, ready: make(chan error, 1)}
	open := time.Now()
	screen := &paintScreen{
		Model: bubble.New(b.Context(), bubble.Deps{
			SessionID: id, FileLinks: "peek", Version: "perf",
			OpenPaged: o.open,
		}),
		markers: append([]string{savedMarker}, paintedAnswers...),
		paint:   make(chan time.Time, 3), idle: make(chan struct{}, 2),
	}
	in, out := io.Pipe()
	defer out.Close()
	p := term.NewProgram(screen, term.Options{In: in, Out: screen, Width: 120, Height: 40, Env: []string{"TERM=xterm-256color"}, Profile: colorprofile.TrueColor})
	done := make(chan error, 1)
	go func() { _, err := p.Run(b.Context()); done <- err }()
	defer func() {
		p.Quit()
		err := awaitPaint(b, done, "program close")
		if o.session != nil {
			require.NoError(b, o.session.Close())
		}
		require.NoError(b, err)
	}()
	require.NoError(b, awaitPaint(b, o.ready, "session open"))
	visible := awaitPaint(b, screen.paint, "saved transcript")
	m.span("open", open, visible)
	m.span("session", o.start, o.opened)
	m.span("page", o.opened, o.paged)
	require.Zero(b, proxy.connections.Load(), "opening a transcript must stay offline")
	require.Empty(b, fake.Arrivals())
	for i, label := range []string{"cold", "warm"} {
		before := proxy.connections.Load()
		submit, painted := sendPaint(b, p, screen, fake, i)
		dials := proxy.connections.Load() - before
		t, arrival := tc.checkTurn(b, o.probe, fake, i, dials, submit, painted)
		m.turn(label, t, submit, arrival, painted)
		m.sample(label+"-dials", float64(dials))
	}
	if tc.httpOnly {
		require.Zero(b, proxy.upgrades.Load())
	} else {
		require.EqualValues(b, 1, proxy.upgrades.Load())
	}
	if tc.httpOnly || tc.fallback {
		require.EqualValues(b, 2, proxy.posts.Load())
	}
	m.sample("sends", float64(len(fake.Arrivals())))
	m.sample("upgrades", float64(proxy.upgrades.Load()))
}

func (tc paintCase) checkTurn(b *testing.B, probe *embedded.ResumeProbe, fake *fakellm.Server, i int, dials int32, submit, painted time.Time) (embedded.ResumeTurn, time.Time) {
	b.Helper()
	turns, arrivals := probe.Turns(), fake.Arrivals()
	require.Len(b, turns, i+1)
	require.Len(b, arrivals, i+1, "one generating send per turn")
	t, a := turns[i], arrivals[i]
	require.True(b, t.OK)
	require.Equal(b, 1, t.Attempts)
	require.Equal(b, tc.compact && !tc.missing, t.Checkpoint)
	ws := !tc.httpOnly && !tc.fallback
	require.Equal(b, ws, a.Socket != 0)
	require.Equal(b, ws && i == 1, a.Previous != "")
	if !ws {
		require.Equal(b, i == 1, t.Reused)
	}
	if i == 1 {
		require.Zero(b, dials, "warm turn redialed")
	}
	texts := fake.Requests()[i].UserTexts
	require.GreaterOrEqual(b, len(texts), i+1)
	require.Equal(b, []string{"1", "2"}[:i+1], texts[len(texts)-i-1:], "missing or repeated follow-up")
	require.False(b, a.At.Before(submit), "speculative request")
	require.NotZero(b, t.Ready)
	require.NotZero(b, t.Restored)
	require.NotZero(b, t.Text)
	require.NotZero(b, t.Connected)
	require.NotZero(b, t.Written)
	require.False(b, t.Text.After(painted))

	require.NotZero(b, t.Encoding)
	require.Positive(b, t.BodyBytes)
	return t, a.At
}

// The spans identify boundaries, not exclusive CPU time. Restore
// includes engine startup, project includes dispatch, and encode includes
// host rewrites. The fake records arrival at HTTP headers or the complete
// WebSocket frame, so write and reply can overlap.
func (m timingSamples) turn(label string, t embedded.ResumeTurn, submit, arrival, painted time.Time) {
	m.span(label+"-restore", t.Started, t.Restored)
	m.span(label+"-project", t.Restored, t.Encoding)
	m.span(label+"-encode", t.Encoding, t.Ready)
	m.span(label+"-prepare", submit, t.Ready)
	m.span(label+"-connect", t.Ready, t.Connected)
	m.span(label+"-write", t.Connected, t.Written)
	m.span(label+"-arrival", submit, arrival)
	m.span(label+"-reply", arrival, t.Text)
	m.span(label+"-paint", t.Text, painted)
	m.span(label+"-total", submit, painted)
	m.sample(label+"-body-B", float64(t.BodyBytes))
	m.sample(label+"-sent-B", float64(t.Bytes))
}

func sendPaint(b *testing.B, p *term.Program, screen *paintScreen, fake *fakellm.Server, i int) (time.Time, time.Time) {
	b.Helper()
	// Hold completion until paint, so the final message can never
	// masquerade as the first streamed text.
	hold := make(chan struct{})
	release := sync.OnceFunc(func() { close(hold) })
	defer release()
	fake.Script(fakellm.Reply{Deltas: []string{paintedAnswers[i]}, Pace: 50 * time.Millisecond, Hold: hold})
	msg := fmt.Sprint(i + 1)
	p.Send(term.KeyPressMsg{Code: rune(msg[0]), Text: msg})
	submit := time.Now()
	p.Send(term.KeyPressMsg{Code: term.KeyEnter})
	painted := awaitPaint(b, screen.paint, "answer")
	release()
	awaitPaint(b, screen.idle, "idle screen")
	return submit, painted
}
