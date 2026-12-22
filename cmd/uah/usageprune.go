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

const usageInterrupted = "interrupted"

func usageLogCounts(logs []session.UsageLog) (histories, runs, skipped, interrupted int) {
	for _, log := range logs {
		switch {
		case log.Action == "skip":
			skipped++
		case log.Action == usageInterrupted:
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
	st := cliStyles
	sep := st.dim.Render(" · ")
	var files []string
	if histories > 0 {
		files = append(files, count(histories, "session log"))
	}
	if runs > 0 {
		files = append(files, count(runs, "run log"))
	}
	if skipped > 0 {
		files = append(files, st.warn.Render(commas(int64(skipped))+" skipped"))
	}
	if !details && (report.DryRun && report.Selected > 0 || skipped > 0 || interrupted > 0) {
		files = append(files, st.dim.Render("--details"))
	}

	var b strings.Builder
	if details && len(report.Logs) > 0 {
		b.WriteByte('\n')
	}
	const indent = "          "
	fmt.Fprint(&b, "  "+st.accent.Render("PRUNE")+"   ")
	if report.DryRun {
		fmt.Fprint(&b, st.bold.Render("Preview")+sep)
		if report.Selected > 0 {
			fmt.Fprintln(&b, usageSavings(report.Selected, exact)+" to reclaim")
		} else {
			fmt.Fprintln(&b, "Nothing to reclaim in eligible logs")
		}
	} else {
		fmt.Fprintln(&b, st.bold.Render("Reclaimed")+" "+usageSavings(report.Removed, exact))
	}
	if len(files) > 0 {
		fmt.Fprintln(&b, indent+strings.Join(files, sep))
	}
	if interrupted > 0 {
		fmt.Fprintln(&b, indent+st.bad.Render("Interrupted on "+count(interrupted, "log"))+". Run the preview again.")
	}
	if report.DryRun && report.Selected > 0 {
		fmt.Fprintln(&b, "\n  "+st.warn.Render("Remove")+"  Per-item token counts "+st.dim.Render("(attribution.items)"))
		fmt.Fprintln(&b, indent+st.dim.Render("UAH stopped recording these in v1.24.4."))
		fmt.Fprintln(&b, "  "+st.ok.Render("Keep")+"    Messages, commands, summaries, token totals and tool estimates")
	}

	return b.String()
}

func usageSavings(n int64, exact bool) string {
	if n == 0 {
		return cliStyles.dim.Render("0 bytes")
	}
	size := diskSize(false)(n)
	if exact {
		size = commas(n) + " bytes"
	}

	return cliStyles.ok.Bold(true).Render(size)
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
		action := cliStyles.ok
		switch item.Action {
		case "would trim":
			action = cliStyles.warn
		case "skip":
			action = cliStyles.dim
		case usageInterrupted:
			action = cliStyles.bad
		}
		t.row(nil, "  "+action.Render(item.Action), size(n), item.Path, styled(cliStyles.dim, item.Reason))
	}

	return t.write(os.Stdout)
}
