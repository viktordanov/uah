package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/charmbracelet/x/term"
	"github.com/urfave/cli/v3"

	"github.com/viktordanov/uah/internal/session"
)

func sessionsPruneUsage(ctx context.Context, cmd *cli.Command) error {
	age, err := pruneIdleAge(cmd, 0)
	if err != nil {
		return err
	}
	// A pipe, redirected output or --json must never consume a reply.
	interactive := !cmd.Bool(flagJSON) && !cmd.IsSet(flagDryRun) &&
		(!cmd.IsSet(flagDelete) || cmd.Bool(flagDelete)) &&
		term.IsTerminal(os.Stdin.Fd()) && term.IsTerminal(os.Stdout.Fd())
	policy := session.UsagePolicy{Delete: !interactive && cmd.Bool(flagDelete), OlderThan: age}
	stateDir := cmd.String("state-dir")
	for {
		report, err := session.PruneUsage(ctx, stateDir, policy)
		if err != nil && (len(report.Logs) == 0 || report.DryRun && !cmd.Bool(flagJSON)) {
			return err
		}
		if writeErr := showUsagePrune(cmd, report); writeErr != nil {
			return writeErr
		}
		if err != nil || !interactive || !report.DryRun || report.Selected == 0 {
			return err
		}
		ok, err := confirmUsage(ctx, os.Stdin, colorOut(os.Stdout))
		if err != nil {
			return err
		}
		if !ok {
			_, err = fmt.Fprintln(colorOut(os.Stdout), "          "+cliStyles.dim.Render("No changes."))
			return err
		}
		// The first scan released its locks before asking. Check ownership
		// again and limit the write to the files just shown.
		policy.Delete, policy.Confirmed = true, &report
	}
}

func confirmUsage(ctx context.Context, in io.Reader, out io.Writer) (bool, error) {
	if _, err := fmt.Fprintf(out, "\n  %s   Remove these per-item counts? %s ", cliStyles.accent.Render("Apply"), cliStyles.bold.Render("[y/N]")); err != nil {
		return false, err
	}
	// The CLI catches interrupts. Let cancellation end the command even
	// when the terminal is still waiting for a newline.
	reply := make(chan bool, 1)
	go func() {
		line, err := bufio.NewReader(in).ReadSlice('\n')
		answer := strings.TrimSpace(string(line))
		reply <- err == nil && (strings.EqualFold(answer, "y") || strings.EqualFold(answer, "yes"))
	}()
	select {
	case <-ctx.Done():
		return false, ctx.Err()
	case ok := <-reply:
		return ok, ctx.Err()
	}
}

func showUsagePrune(cmd *cli.Command, report session.UsagePrune) error {
	if cmd.Bool(flagJSON) {
		return writeJSON(os.Stdout, report)
	}
	details, exact := cmd.Bool(flagPruneDetails), cmd.Bool("bytes")
	if details && len(report.Logs) > 0 {
		if err := usageDetails(report, exact); err != nil {
			return err
		}
	}
	_, err := fmt.Fprint(colorOut(os.Stdout), usageSummary(report, exact, details))

	return err
}

func usageLogCounts(logs []session.UsageLog) (histories, runs, skipped, interrupted int) {
	for _, log := range logs {
		switch {
		case log.Action == "skip":
			skipped++
		case log.Action == pruneInterrupted:
			interrupted++
		case strings.HasPrefix(log.Path, "sessions/"):
			histories++
		default:
			runs++
		}
	}

	return histories, runs, skipped, interrupted
}

// Keep the normal output bounded even when thousands of runs are skipped.
func usageSummary(report session.UsagePrune, exact, details bool) string {
	histories, runs, skipped, interrupted := usageLogCounts(report.Logs)
	summary := pruneSummary{
		dryRun: report.DryRun, hasWork: report.Selected > 0, selected: report.Selected, removed: report.Removed,
		target: "eligible logs", unit: pruneLog, skipped: skipped, interrupted: interrupted,
		remove: "Per-item token counts " + cliStyles.dim.Render("(attribution.items)"),
		keep:   "Messages, commands, summaries, token totals and tool estimates",
		note:   "UAH stopped recording these in v1.24.4.",
	}
	if histories > 0 {
		summary.files = append(summary.files, count(histories, "session log"))
	}
	if runs > 0 {
		summary.files = append(summary.files, count(runs, "run log"))
	}

	return summary.render(exact, details)
}

func usageDetails(report session.UsagePrune, exact bool) error {
	size := diskSize(exact)
	var t table
	unit := "SAVINGS"
	if exact {
		unit = pruneBytes
	}
	t.header("  ACTION", unit, "PATH IN STATE DIRECTORY", "REASON")
	t.alignRight(1)
	for _, item := range report.Logs {
		n := item.Removed
		if report.DryRun {
			n = item.Selected
		}
		t.row(nil, pruneAction(item.Action), size(n), item.Path, styled(cliStyles.dim, item.Reason))
	}

	return t.write(os.Stdout)
}
