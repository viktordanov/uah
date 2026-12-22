package main

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/viktordanov/uah/internal/session"
)

func TestUsageSummaryManyLogs(t *testing.T) {
	t.Parallel()
	report := session.UsagePrune{DryRun: true}
	for range 10000 {
		report.Logs = append(report.Logs, session.UsageLog{Action: "skip", Path: "sessions/busy.session.jsonl", Reason: "active session"})
	}
	for range 200 {
		report.Logs = append(report.Logs, session.UsageLog{Action: "would trim", Path: "runs/id/events.jsonl", Selected: 25})
		report.Selected += 25
	}
	text := usageSummary(report, true, false)
	assert.Contains(t, text, "5000 bytes from 200 run logs")
	assert.Contains(t, text, "Skipped 10000 logs")
	assert.Contains(t, text, "--details")
	assert.NotContains(t, text, ".jsonl")
	assert.LessOrEqual(t, strings.Count(text, "\n"), 6)
	assert.NotContains(t, usageSummary(report, true, true), "--details")

	partial := session.UsagePrune{Removed: 25, Logs: []session.UsageLog{{Action: "trimmed", Path: "sessions/a.session.jsonl"}, {Action: "interrupted", Path: "runs/id/events.jsonl"}}}
	text = usageSummary(partial, true, false)
	assert.Contains(t, text, "Reclaimed 25 bytes from 1 session log.")
	assert.Contains(t, text, "Interrupted on 1 log")
	assert.NotContains(t, text, "1 run log")
}
