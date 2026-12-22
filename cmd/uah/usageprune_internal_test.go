package main

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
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
	summary := usageSummary(report, true, false)
	assert.Contains(t, summary, cliStyles.accent.Render("PRUNE"))
	text := ansi.Strip(summary)
	assert.Contains(t, text, "  PRUNE   Preview · 5,000 bytes to reclaim\n          200 run logs · 10,000 skipped")
	assert.Contains(t, text, "\n\n  Remove  Per-item token counts")
	assert.Contains(t, text, "\n  Keep    Messages")
	assert.Contains(t, text, "--details")
	for _, line := range strings.Split(text, "\n") {
		assert.LessOrEqual(t, ansi.StringWidth(line), 80)
	}
	assert.NotContains(t, text, ".jsonl")
	assert.LessOrEqual(t, strings.Count(text, "\n"), 6)
	assert.NotContains(t, usageSummary(report, true, true), "--details")

	partial := session.UsagePrune{Removed: 25, Logs: []session.UsageLog{{Action: "trimmed", Path: "sessions/a.session.jsonl"}, {Action: "interrupted", Path: "runs/id/events.jsonl"}}}
	text = ansi.Strip(usageSummary(partial, true, false))
	assert.Contains(t, text, "Reclaimed 25 bytes")
	assert.Contains(t, text, "1 session log")
	assert.NotContains(t, text, "to reclaim")
	assert.Contains(t, text, "Interrupted on 1 log")
	assert.NotContains(t, text, "1 run log")
}
