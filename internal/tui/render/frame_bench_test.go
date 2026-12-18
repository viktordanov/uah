package render_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/citations"
	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/internal/tui/render"
	"github.com/viktordanov/uah/internal/tui/state"
)

// Frame benchmarks for paths that run on every frame or event, with the
// session's size as the parameter:
//
//	go test -run '^$' -bench 'AgentsFrame|CitedStream|FinishedRunEdit' -benchmem ./internal/tui/render

var benchAt = time.Date(2026, 9, 24, 12, 0, 0, 0, time.UTC)

// benchRun is one finished run: a message, calls of a command, the
// agent's commentary halfway, and a final answer.
func benchRun(i, calls int) []any {
	run := fmt.Sprintf("run-%d", i)
	evs := []any{
		core.RunStarted{At: benchAt, RunID: run},
		core.UserMessage{At: benchAt, ID: fmt.Sprintf("m%d", i), Text: fmt.Sprintf("fix bug %d in the handler", i)},
		core.TurnStarted{At: benchAt, Turn: 1},
	}
	for c := range calls {
		id := fmt.Sprintf("c%d-%d", i, c)
		evs = append(evs,
			core.ToolCalled{At: benchAt, CallID: id, Name: "Bash", Label: "cat bar.go", Arguments: `{"command":"cat internal/foo/bar.go"}`},
			core.ToolFinished{At: benchAt, CallID: id, Name: "Bash", OK: true, Detail: "exit 0"},
		)
		if c == calls/2 {
			evs = append(evs, core.AssistantMessage{At: benchAt, Text: "Looking at the handler next."})
		}
	}

	return append(evs,
		core.AssistantMessage{At: benchAt, Text: fmt.Sprintf("## Answer %d\n\n- **one** and `two`\n\nSee internal/foo/bar.go.", i), Final: true},
		core.RunFinished{At: benchAt, Result: core.Result{Request: core.Request{RunID: run}, Status: core.StatusOK, Wall: time.Second}},
		session.Idle{At: benchAt},
	)
}

func benchSession(runs, calls int, folds bool) state.State {
	s := state.New(benchAt)
	s, _ = state.Reduce(s, session.SessionOpened{At: benchAt, ID: "3f2a1b2c-0000-4000-8000-000000000000", Engine: "embedded"})
	s.NoRunFolds = !folds
	for i := range runs {
		s = reduceAll(s, benchRun(i, calls)...)
	}

	return s
}

func reduceAll(s state.State, evs ...any) state.State {
	for _, ev := range evs {
		s, _ = state.Reduce(s, ev)
	}

	return s
}

func benchFrame(s state.State, c *render.Cache) string {
	out, _ := render.Screen(s, c, render.Frame{Width: 100, Height: 50, Composer: "λ ", ComposerHeight: 1})

	return out
}

// BenchmarkAgentsFrame is a clock tick and its frame, with the program
// status the shell reports, while one of the session's subagents works
// and the others have finished.
func BenchmarkAgentsFrame(b *testing.B) {
	for _, agents := range []int{0, 50, 500} {
		b.Run(fmt.Sprintf("agents=%d", agents), func(b *testing.B) {
			s := benchSession(50, 5, false)
			s = reduceAll(s, core.RunStarted{At: benchAt, RunID: "live"}, core.TurnStarted{At: benchAt, Turn: 1})
			for a := range agents {
				detail := engine.AgentCompleted
				if a == agents-1 {
					detail = engine.AgentRunning
				}
				id := fmt.Sprintf("3f2a1b2c-0000-4000-8000-%012d", a)
				s, _ = state.Reduce(s, engine.AgentUpdated{At: benchAt, ID: id, Nickname: fmt.Sprintf("N%d", a), State: detail, Started: benchAt, CallID: "spawn-" + id, Task: "a task"})
			}
			c := render.NewCache(render.Amber)
			benchFrame(s, c)
			now := benchAt
			b.ReportAllocs()
			for b.Loop() {
				now = now.Add(100 * time.Millisecond)
				s, _ = state.Reduce(s, state.Tick{Now: now})
				benchFrame(s, c)
				_ = s.ProgramStatus()
			}
		})
	}
}

// BenchmarkCitedStream streams an answer of 40 paragraphs, 16 kB, a
// piece and a frame at a time; "cited" ends each paragraph with a web
// search's citation.
func BenchmarkCitedStream(b *testing.B) {
	for _, cited := range []bool{false, true} {
		b.Run(fmt.Sprintf("cited=%v", cited), func(b *testing.B) {
			var pieces []string
			for p := range 40 {
				for w := range 20 {
					pieces = append(pieces, fmt.Sprintf("word%d and more ", w))
				}
				end := "done.\n\n"
				if cited {
					end = fmt.Sprintf("done %sciteturn%dsearch0%s.\n\n", string(citations.Start), p, string(citations.End))
				}
				pieces = append(pieces, end)
			}
			s := benchSession(20, 5, false)
			s = reduceAll(s, core.RunStarted{At: benchAt, RunID: "live"}, core.TurnStarted{At: benchAt, Turn: 1})
			c := render.NewCache(render.Amber)
			benchFrame(s, c)
			b.ReportAllocs()
			n := 0
			for b.Loop() {
				n++
				id := fmt.Sprintf("msg-%d", n)
				for _, piece := range pieces {
					s, _ = state.Reduce(s, engine.TextDelta{At: benchAt, ItemID: id, Text: piece})
					benchFrame(s, c)
				}
				s, _ = state.Reduce(s, core.AssistantMessage{At: benchAt, Text: strings.Join(pieces, ""), Final: true})
			}
		})
	}
}

// BenchmarkFinishedRunEdit is a subagent's tool call, and its frame,
// while the subagent's spawning run has finished: an edit of a row in a
// finished run, with the window scrolled up from the end.
func BenchmarkFinishedRunEdit(b *testing.B) {
	for _, calls := range []int{20, 200} {
		for _, folds := range []bool{false, true} {
			b.Run(fmt.Sprintf("calls=%d/folds=%v", calls, folds), func(b *testing.B) {
				s := benchSession(200, 10, folds)
				evs := benchRun(200, calls)
				mid := 3 + calls
				spawn := engine.AgentUpdated{At: benchAt, ID: "bg", Nickname: "Bg", State: engine.AgentRunning, Started: benchAt, CallID: "spawn-bg", Task: "a task"}
				s = reduceAll(s, evs[:mid]...)
				s = reduceAll(s, spawn)
				s = reduceAll(s, evs[mid:]...)
				s, _ = state.Reduce(s, state.ScrollBy{Lines: 300})
				c := render.NewCache(render.Amber)
				benchFrame(s, c)
				b.ReportAllocs()
				n := 0
				for b.Loop() {
					n++
					call := core.ToolCalled{At: benchAt, CallID: fmt.Sprintf("bg-%d", n), Name: "Bash", Label: "ls"}
					s, _ = state.Reduce(s, engine.AgentActivity{At: benchAt, ID: "bg", Event: call})
					benchFrame(s, c)
				}
			})
		}
	}
}
