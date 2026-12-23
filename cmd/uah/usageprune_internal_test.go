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

func TestPruneStorageSummary(t *testing.T) {
	t.Parallel()
	for _, unit := range []string{"cache", "scratch folder"} {
		t.Run(unit, func(t *testing.T) {
			var counts pruneCounts
			for range 10000 {
				counts.add("skip", "", false)
			}
			for range 200 {
				counts.add("keep", "", false)
			}
			counts.add("would delete", "", false)
			summary := pruneSummary{dryRun: true, total: 4096, selected: 2048, target: "test storage"}
			if unit == "cache" {
				summary.overBudget = 1024
			}
			counts.describe(&summary, unit)
			text := ansi.Strip(summary.render(true, false))
			assert.Contains(t, text, "1 "+unit+" · 200 kept · 10,000 skipped · --details")
			assert.Contains(t, text, "2,048 bytes to reclaim")
			assert.Contains(t, text, "4,096 bytes in test storage")
			assert.Contains(t, text, "--delete")
			if unit == "cache" {
				assert.Contains(t, text, "1,024 bytes over budget")
			}
			for _, line := range strings.Split(text, "\n") {
				assert.LessOrEqual(t, ansi.StringWidth(line), 80)
			}
			assert.LessOrEqual(t, strings.Count(text, "\n"), 8)
			assert.NotContains(t, ansi.Strip(summary.render(true, true)), "--details")

			// A zero-byte file can still be selected for removal.
			summary.selected = 0
			assert.Contains(t, ansi.Strip(summary.render(true, false)), "0 bytes to reclaim")

			counts = pruneCounts{}
			counts.add("interrupted", "", false)
			partial := pruneSummary{selected: 4096, removed: 256}
			counts.describe(&partial, unit)
			text = ansi.Strip(partial.render(true, false))
			assert.Contains(t, text, "Deleted 256 bytes")
			assert.Contains(t, text, "Interrupted on 1 "+unit)
			assert.NotContains(t, text, "4,096")
			assert.NotContains(t, text, "--delete")
		})
	}
}

func TestPruneStorageWarnings(t *testing.T) {
	t.Parallel()
	for _, n := range []int64{0, 7} {
		var counts pruneCounts
		counts.add("skip", "could not measure all scratch", true)
		p := pruneSummary{dryRun: true, total: n, target: "session scratch"}
		counts.describe(&p, "scratch folder")
		text := ansi.Strip(p.render(true, false))
		assert.Contains(t, text, "Incomplete scan · at least "+commas(n)+" bytes")
		assert.NotContains(t, text, "Nothing to reclaim")
		assert.Contains(t, text, "--details")
	}
	var counts pruneCounts
	counts.add("deleted", "1 entries could not be moved and stay", false)
	counts.add("deleted", "", false)
	p := pruneSummary{removed: 5}
	counts.describe(&p, "scratch folder")
	text := ansi.Strip(p.render(true, false))
	assert.Contains(t, text, "Deleted 5 bytes")
	assert.Contains(t, text, "Partial cleanup")
	assert.Contains(t, text, "--details")
	assert.NotContains(t, text, "--delete")
}
