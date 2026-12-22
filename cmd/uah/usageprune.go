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
		ok, err := confirmUsage(ctx, os.Stdin, os.Stdout)
		if err != nil {
			return err
		}
		if !ok {
			_, err = fmt.Fprintln(os.Stdout, "No changes.")
			return err
		}
		// The first scan released its locks before asking. Check ownership
		// again and limit the write to the files just shown.
		policy.Delete, policy.Confirmed = true, &report
	}
}

func confirmUsage(ctx context.Context, in io.Reader, out io.Writer) (bool, error) {
	if _, err := fmt.Fprint(out, "Remove these per-item breakdowns? [y/N] "); err != nil {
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
	_, err := fmt.Fprint(os.Stdout, usageSummary(report, exact, details))

	return err
}

// Keep the normal output bounded even when thousands of runs are skipped.
func usageSummary(report session.UsagePrune, exact, details bool) string {
	var histories, runs, skipped, interrupted int
	for _, log := range report.Logs {
		switch {
		case log.Action == "skip":
			skipped++
		case log.Action == "interrupted":
			interrupted++
		case strings.HasPrefix(log.Path, "sessions/"):
			histories++
		default:
			runs++
		}
	}
	var b strings.Builder
	var files []string
	if histories > 0 {
		files = append(files, plural(histories, "session log"))
	}
	if runs > 0 {
		files = append(files, plural(runs, "run log"))
	}
	size := func(n int64) string {
		if exact {
			return fmt.Sprintf("%d bytes", n)
		}
		return diskSize(false)(n)
	}
	if report.DryRun {
		if report.Selected == 0 {
			b.WriteString("Preview · Nothing to reclaim in eligible logs.\n")
		} else {
			fmt.Fprintf(&b, "Preview · Reclaim %s from %s.\n", size(report.Selected), strings.Join(files, " and "))
			b.WriteString("Remove only per-item token counts (attribution.items).\n")
			b.WriteString("Keep messages, commands, summaries, token totals and tool estimates.\n")
		}
		b.WriteString("UAH stopped recording per-item counts in v1.24.4.\n")
	} else {
		fmt.Fprintf(&b, "Reclaimed %s", size(report.Removed))
		if len(files) > 0 {
			fmt.Fprintf(&b, " from %s", strings.Join(files, " and "))
		}
		b.WriteString(".\n")
	}
	if skipped > 0 {
		fmt.Fprintf(&b, "Skipped %s.\n", plural(skipped, "log"))
	}
	if interrupted > 0 {
		fmt.Fprintf(&b, "Interrupted on %s. Run the preview again.\n", plural(interrupted, "log"))
	}
	if !details && (report.DryRun && len(files) > 0 || skipped > 0 || interrupted > 0) {
		b.WriteString("Use --details for paths and skip reasons.\n")
	}

	return b.String()
}

func usageDetails(report session.UsagePrune, exact bool) error {
	size := diskSize(exact)
	var t table
	unit := "SAVINGS"
	if exact {
		unit = pruneBytes
	}
	t.header("ACTION", unit, "REASON", "PATH IN STATE DIRECTORY")
	t.alignRight(1)
	for _, item := range report.Logs {
		n := item.Removed
		if report.DryRun {
			n = item.Selected
		}
		t.row(nil, item.Action, size(n), item.Reason, item.Path)
	}

	return t.write(os.Stdout)
}
