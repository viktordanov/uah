package main

import (
	"bytes"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/viktordanov/uah-core/run/core"
	uaharness "github.com/viktordanov/uah-core/run/harness"

	"github.com/viktordanov/uah/internal/contextprep"
	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/patch"
	"github.com/viktordanov/uah/internal/session"
)

// TestPrintTranscript_Diff prints an applied patch as plain +/- lines,
// from a call's raw patch or the {"input": patch} of a call recorded when
// apply_patch was a function tool.
func TestPrintTranscript_Diff(t *testing.T) {
	t.Parallel()
	for _, args := range []string{
		`{"input":"*** Begin Patch\n*** Update File: a.go\n@@\n-x\n+y\n*** End Patch"}`,
		"*** Begin Patch\n*** Update File: a.go\n@@\n-x\n+y\n*** End Patch\n",
	} {
		printDiff(t, args)
	}
}

func printDiff(t *testing.T, args string) {
	t.Helper()
	at := time.Date(2026, 9, 24, 12, 0, 0, 0, time.UTC)
	run := session.LoadedRun{
		Record: uaharness.RunRecord{Result: core.Result{Request: core.Request{RunID: "r1"}, Status: core.StatusOK, StartedAt: at}},
		Events: []core.Event{
			core.ToolCalled{At: at, CallID: "c1", Name: "apply_patch", Label: args, Arguments: args},
			engine.PatchApplied{At: at, CallID: "c1", Files: []patch.FileDiff{{
				Op: "update", Path: "a.go", Added: 1, Removed: 1,
				Hunks: []patch.DiffHunk{{Lines: []patch.DiffLine{
					{Kind: " ", Old: 1, New: 1, Text: "package a"},
					{Kind: "-", Old: 2, Text: "x"},
					{Kind: "+", New: 2, Text: "y"},
				}}},
			}}},
		},
	}
	var out bytes.Buffer
	printTranscript(&out, session.Info{ID: "s1", Provider: "openai", Model: "gpt-5.5", Workspace: "/w"}, []session.LoadedRun{run})

	assert.Contains(t, out.String(), "  → apply_patch  a.go\n"+
		"    Edited a.go (+1 -1)\n"+
		"         1  package a\n"+
		"         2 -x\n"+
		"         2 +y\n")
}

// TestPrintTranscript_Rewind names the message the session went back to.
func TestPrintTranscript_Rewind(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 9, 24, 12, 0, 0, 0, time.UTC)
	run := session.LoadedRun{
		Record: uaharness.RunRecord{Result: core.Result{Request: core.Request{RunID: "r1"}, Status: core.StatusOK, StartedAt: at}},
		Events: []core.Event{
			core.UserMessage{At: at, ID: "m1", Text: "fix the build"},
			core.AssistantMessage{At: at, Text: "done", Final: true},
			engine.Rewound{At: at, MessageID: "m1"},
		},
	}
	var out bytes.Buffer
	printTranscript(&out, session.Info{ID: "s1", Provider: "openai", Model: "gpt-5.5", Workspace: "/w"}, []session.LoadedRun{run})

	assert.Contains(t, out.String(), "✓ done\n↺ went back to before \"fix the build\"; it and what followed left the agent's context\n")
}

// TestPrintTranscript_Prepared prints the prepared context as one line,
// as a developer message and as the user message of an earlier version.
func TestPrintTranscript_Prepared(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 9, 24, 12, 0, 0, 0, time.UTC)
	text := "<context_preparation>\nx\n</context_preparation>"
	run := session.LoadedRun{
		Record: uaharness.RunRecord{Result: core.Result{Request: core.Request{RunID: "r1"}, Status: core.StatusOK, StartedAt: at}},
		Events: []core.Event{
			core.DeveloperMessage{At: at, ID: "p1", Text: text},
			core.UserMessage{At: at, ID: "p0", Text: text},
			core.DeveloperMessage{At: at, ID: "empty", Text: contextprep.Empty},
			core.DeveloperMessage{At: at, ID: "d1", Text: "more"},
			core.UserMessage{At: at, ID: "m1", Text: "fix the build"},
		},
	}
	var out bytes.Buffer
	printTranscript(&out, session.Info{ID: "s1", Provider: "openai", Model: "gpt-5.5", Workspace: "/w"}, []session.LoadedRun{run})

	assert.Contains(t, out.String(), "  (prepared context, 46 bytes)\n  (prepared context, 46 bytes)\n  (developer message, 4 bytes)\n› fix the build\n")
}

// TestTranscriptHead_Name: uah sessions show names a renamed session.
func TestTranscriptHead_Name(t *testing.T) {
	t.Parallel()
	info := session.Info{ID: "s1", Provider: "openai", Model: "gpt-5.5", Workspace: "/w"}
	assert.Equal(t, "session s1 · openai/gpt-5.5 · /w", transcriptHead(info))
	info.Name = "login bug"
	assert.Equal(t, "session s1 · login bug · openai/gpt-5.5 · /w", transcriptHead(info))
}
