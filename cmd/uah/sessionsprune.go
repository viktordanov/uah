package main

import (
	"context"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/urfave/cli/v3"

	"github.com/viktordanov/uah/internal/session"
)

const (
	subPrune         = "prune"
	pruneBytes       = "BYTES"
	pruneLog         = "log"
	pruneInterrupted = "interrupted"
	pruneDeleted     = "deleted"
	flagBudget       = "budget"
	flagOlderThan    = "older-than"
	flagDelete       = "delete"
	flagScratch      = "scratch"
	flagUsageItems   = "usage-items"
	flagPruneDetails = "details"
)

func sessionsPruneCommand(stateDir, jsonFlag cli.Flag) *cli.Command {
	return &cli.Command{
		Name:  subPrune,
		Usage: "preview or prune managed Go caches, idle scratch or repeated usage details",
		Description: "Preview with --dry-run. Add --details for paths and reasons.\n" +
			"For caches and scratch, only --delete applies changes. For --usage-items,\n" +
			"a terminal asks before applying.\n" +
			"\n" +
			"--caches removes verified build outputs of the managed Go caches.\n" +
			"With no age or budget, keep the last 14 days. A budget alone considers all ages,\n" +
			"oldest first. Give both to restrict eviction to caches older than the cutoff.\n" +
			"Sessions, unknown files, pinned caches and legacy scratch are always kept.\n" +
			"\n" +
			"--scratch empties the scratch directories ($TMPDIR, and the auto-reviewer's) of\n" +
			"sessions idle for longer than --older-than (default 14d): what their commands\n" +
			"left there, such as builds, clones and diffs. The managed Go cache stays, and so\n" +
			"do the session and its history. An open session, a busy child or a background\n" +
			"job keeps its scratch. A resumed session finds its $TMPDIR empty.\n\n" +
			"--usage-items removes per-item usage maps from closed sessions and finished run\n" +
			"logs. UAH v1.24.4 stopped writing these maps. Messages and totals stay.\n" +
			"All ages unless --older-than is set.\n" +
			"With --json or redirected input or output, only --delete applies changes.",
		Flags: []cli.Flag{
			stateDir, jsonFlag,
			&cli.BoolFlag{Name: "caches", Usage: "target managed build caches"},
			&cli.BoolFlag{Name: flagScratch, Usage: "target the scratch directories of idle sessions"},
			&cli.BoolFlag{Name: flagUsageItems, Usage: "target repeated per-item usage in closed histories"},
			&cli.StringFlag{Name: flagOlderThan, Usage: "minimum idle time, e.g. 14d or 48h"},
			&cli.StringFlag{Name: flagBudget, Usage: "total cache payload limit, e.g. 2G, 512MiB or 0 bytes (--caches only)"},
			&cli.BoolFlag{Name: flagDryRun, Usage: "preview without prompting or writing"},
			&cli.BoolFlag{Name: flagDelete, Usage: "apply cache or scratch cleanup, or run usage cleanup in scripts"},
			&cli.BoolFlag{Name: flagPruneDetails, Usage: "show paths, sizes and skip reasons"},
			&cli.BoolFlag{Name: "bytes", Usage: "print exact byte counts (always used with --json)"},
		},
		OnUsageError: onUsageError,
		Action:       sessionsPrune,
	}
}

func pruneUsage() error {
	st := cliStyles
	_, err := fmt.Fprintf(colorOut(os.Stderr),
		"  %s   Choose one target for %s\n\n"+
			"          %s       Managed Go build outputs\n"+
			"          %s      Temporary files from idle sessions\n"+
			"          %s  Repeated token counts in older logs\n\n"+
			"          %s to preview · %s for paths and reasons\n",
		st.accent.Render("PRUNE"), st.bold.Render("uah sessions prune"),
		st.bold.Render("--caches"), st.bold.Render("--scratch"), st.bold.Render("--usage-items"),
		st.ok.Render("--dry-run"), st.dim.Render("--details"))
	if err != nil {
		return err
	}

	return cli.Exit("", exitUsage)
}

func sessionsPrune(ctx context.Context, cmd *cli.Command) error {
	if !allSessionPaths(cmd) {
		return cli.Exit("uah sessions prune applies to all sessions. Use a nonempty --state-dir without filters or extra arguments.", exitUsage)
	}
	if cmd.Bool(flagUsageItems) {
		if cmd.Bool("caches") || cmd.Bool(flagScratch) {
			return pruneUsage()
		}

		return sessionsPruneUsage(ctx, cmd)
	}
	if cmd.Bool("caches") == cmd.Bool(flagScratch) {
		return pruneUsage()
	}
	if cmd.Bool(flagScratch) {
		return sessionsPruneScratch(ctx, cmd)
	}
	policy, err := cachePolicy(cmd)
	if err != nil {
		return err
	}
	report, err := session.PruneCaches(ctx, cmd.String("state-dir"), policy)
	if err != nil && !report.AttemptedDeletion() {
		return err
	}
	if cmd.Bool(flagJSON) {
		if writeErr := writeJSON(os.Stdout, report); writeErr != nil {
			return writeErr
		}
	} else if writeErr := printCachePrune(report, cmd.Bool("bytes"), cmd.Bool(flagPruneDetails)); writeErr != nil {
		return writeErr
	}

	return err
}

func pruneIdleAge(cmd *cli.Command, defaultAge time.Duration) (time.Duration, error) {
	switch {
	case cmd.IsSet(flagDryRun) && cmd.IsSet(flagDelete):
		return 0, cli.Exit("choose one of --dry-run or --delete", exitUsage)
	case cmd.IsSet(flagBudget):
		return 0, cli.Exit("--budget applies to --caches only", exitUsage)
	case cmd.IsSet(flagOlderThan):
		age := cacheAge(cmd.String(flagOlderThan))
		if age <= 0 {
			return 0, cli.Exit("--older-than needs a positive duration, e.g. 14d or 48h", exitUsage)
		}

		return age, nil
	default:
		return defaultAge, nil
	}
}

func sessionsPruneScratch(ctx context.Context, cmd *cli.Command) error {
	age, err := pruneIdleAge(cmd, 14*24*time.Hour)
	if err != nil {
		return err
	}
	policy := session.ScratchPolicy{Delete: cmd.Bool(flagDelete), OlderThan: age}
	report, err := session.PruneScratch(ctx, cmd.String("state-dir"), policy)
	if err != nil && !report.AttemptedDeletion() && len(report.Items) == 0 {
		return err
	}
	if cmd.Bool(flagJSON) {
		if writeErr := writeJSON(os.Stdout, report); writeErr != nil {
			return writeErr
		}
	} else if writeErr := printScratchPrune(report, cmd.Bool("bytes"), cmd.Bool(flagPruneDetails)); writeErr != nil {
		return writeErr
	}

	return err
}

func cachePolicy(cmd *cli.Command) (session.CachePolicy, error) {
	policy := session.CachePolicy{Delete: cmd.Bool(flagDelete)}
	if cmd.IsSet(flagDryRun) && cmd.IsSet(flagDelete) {
		return policy, cli.Exit("choose one of --dry-run or --delete", exitUsage)
	}
	if cmd.IsSet(flagBudget) {
		n, ok := cacheBudget(cmd.String(flagBudget))
		if !ok {
			return policy, cli.Exit("--budget needs a nonnegative integer size, e.g. 1G or 512MiB", exitUsage)
		}
		policy.Budget = &n
	}
	if cmd.IsSet(flagOlderThan) {
		policy.OlderThan = cacheAge(cmd.String(flagOlderThan))
		if policy.OlderThan <= 0 {
			return policy, cli.Exit("--older-than needs a positive duration, e.g. 14d or 48h", exitUsage)
		}
	} else if policy.Budget == nil {
		policy.OlderThan = 14 * 24 * time.Hour
	}

	return policy, nil
}

func cacheAge(s string) time.Duration {
	if days, ok := strings.CutSuffix(s, "d"); ok {
		const day = 24 * time.Hour
		n, err := strconv.ParseUint(days, 10, 63)
		if err != nil || n > math.MaxInt64/uint64(day) {
			return 0
		}

		return time.Duration(n) * day
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0
	}

	return d
}

func cacheBudget(s string) (int64, bool) {
	digits := strings.TrimRightFunc(s, func(r rune) bool { return r < '0' || r > '9' })
	units := map[string]uint64{
		"": 1, "b": 1, "k": 1 << 10, "kib": 1 << 10, "m": 1 << 20, "mib": 1 << 20, "g": 1 << 30, "gib": 1 << 30,
	}
	scale, ok := units[strings.ToLower(s[len(digits):])]
	n, err := strconv.ParseUint(digits, 10, 63)
	if err != nil || !ok || n > math.MaxInt64/scale {
		return 0, false
	}

	return int64(n * scale), true
}

func printCachePrune(report session.CachePrune, exact, details bool) error {
	var counts pruneCounts
	var t table
	size := diskSize(exact)
	if details && len(report.Caches) > 0 {
		t.header("  ACTION", "KIND", "LAST USED", pruneUnit(exact), "PATH IN STATE DIRECTORY", "REASON")
		t.alignRight(3)
	}
	for i := range report.Caches {
		item := &report.Caches[i]
		counts.add(item.Action, item.Reason, item.Incomplete)
		if details {
			t.row(nil, pruneAction(item.Action), item.Kind, ago(item.LastUsed), size(item.Bytes), item.Path, styled(cliStyles.dim, item.Reason))
		}
	}
	summary := pruneSummary{
		dryRun: report.DryRun, selected: report.Selected, removed: report.Removed,
		target: "managed caches", total: report.Managed, overBudget: report.OverBudget,
		remove: "Build outputs in eligible Go caches",
		keep:   "Sessions, scratch files, pinned and legacy caches",
	}
	counts.describe(&summary, "cache")

	return printPrune(&t, summary, exact, details)
}

func printScratchPrune(report session.ScratchPrune, exact, details bool) error {
	var counts pruneCounts
	var t table
	size := diskSize(exact)
	if details && len(report.Items) > 0 {
		t.header("  ACTION", "LAST USED", pruneUnit(exact), "PATH IN STATE DIRECTORY", "REASON")
		t.alignRight(2)
	}
	for i := range report.Items {
		item := &report.Items[i]
		counts.add(item.Action, item.Reason, item.Incomplete)
		if details {
			t.row(nil, pruneAction(item.Action), ago(item.LastUsed), size(item.Bytes), item.Path, styled(cliStyles.dim, item.Reason))
		}
	}
	summary := pruneSummary{
		dryRun: report.DryRun, selected: report.Selected, removed: report.Removed,
		target: "session scratch", total: report.Scratch,
		remove: "Temporary files from idle sessions and their reviewers",
		keep:   "Sessions, messages, tool output and managed Go caches",
	}
	counts.describe(&summary, "scratch folder")

	return printPrune(&t, summary, exact, details)
}

func pruneUnit(exact bool) string {
	if exact {
		return pruneBytes
	}

	return "SIZE"
}

func pruneAction(action string) string {
	style := cliStyles.dim
	switch action {
	case "would delete", "would trim":
		style = cliStyles.warn
	case pruneDeleted, "trimmed":
		style = cliStyles.ok
	case pruneInterrupted:
		style = cliStyles.bad
	}

	return "  " + style.Render(action)
}

type pruneCounts struct {
	affected, kept, skipped, interrupted int
	partial, incomplete                  bool
}

func (c *pruneCounts) add(action, reason string, incomplete bool) {
	c.incomplete = c.incomplete || incomplete
	c.partial = c.partial || action == pruneDeleted && reason != ""
	switch action {
	case "would delete", pruneDeleted:
		c.affected++
	case "keep":
		c.kept++
	case pruneInterrupted:
		c.interrupted++
	default:
		c.skipped++
	}
}

func (c pruneCounts) describe(summary *pruneSummary, unit string) {
	summary.unit = unit
	summary.partial, summary.incomplete = c.partial, c.incomplete
	if c.affected > 0 {
		summary.files = append(summary.files, count(c.affected, unit))
	}
	if c.kept > 0 {
		summary.files = append(summary.files, commas(int64(c.kept))+" kept")
	}
	summary.skipped, summary.interrupted = c.skipped, c.interrupted
	summary.hasWork = c.affected > 0 // Empty files may also be removed.
}

// Every target shares a bounded summary. Paths are formatted only on request.
type pruneSummary struct {
	dryRun, hasWork, partial, incomplete bool
	selected, removed, total, overBudget int64
	target, remove, keep, note, unit     string
	files                                []string
	skipped, interrupted                 int
}

func printPrune(t *table, summary pruneSummary, exact, details bool) error {
	if len(t.rows) > 0 {
		if err := t.write(os.Stdout); err != nil {
			return err
		}
	}
	_, err := fmt.Fprint(colorOut(os.Stdout), summary.render(exact, details))

	return err
}

func (p pruneSummary) render(exact, details bool) string {
	st := cliStyles
	sep := st.dim.Render(" · ")
	var b strings.Builder
	const indent = "          "
	if p.skipped > 0 {
		p.files = append(p.files, st.warn.Render(commas(int64(p.skipped))+" skipped"))
	}
	if details && (len(p.files) > 0 || p.interrupted > 0) {
		b.WriteByte('\n')
	}
	fmt.Fprint(&b, "  "+st.accent.Render("PRUNE")+"   ")
	if p.dryRun {
		fmt.Fprint(&b, st.bold.Render("Preview")+sep)
		if p.hasWork {
			fmt.Fprintln(&b, pruneSavings(p.selected, exact)+" to reclaim")
		} else if p.incomplete {
			fmt.Fprintln(&b, "Nothing selected in "+p.target)
		} else {
			fmt.Fprintln(&b, "Nothing to reclaim in "+p.target)
		}
	} else {
		verb := "Deleted"
		if p.unit == pruneLog {
			verb = "Reclaimed"
		}
		fmt.Fprintln(&b, st.bold.Render(verb)+" "+pruneSavings(p.removed, exact))
	}
	if !details && (p.dryRun && len(p.files) > 0 || p.skipped > 0 || p.interrupted > 0 || p.partial) {
		p.files = append(p.files, st.dim.Render("--details"))
	}
	if len(p.files) > 0 {
		fmt.Fprintln(&b, indent+strings.Join(p.files, sep))
	}
	p.writeTotals(&b, exact)
	if p.dryRun && p.hasWork {
		p.writeScope(&b)
	}

	return b.String()
}

func (p pruneSummary) writeTotals(b *strings.Builder, exact bool) {
	st := cliStyles
	const indent = "          "
	if p.incomplete {
		fmt.Fprintln(b, indent+st.warn.Render("Incomplete scan · at least "+pruneSize(p.total, exact)+" in "+p.target))
	} else if p.total > 0 {
		fmt.Fprintln(b, indent+st.dim.Render(pruneSize(p.total, exact)+" in "+p.target+" before cleanup"))
	}
	if p.overBudget > 0 {
		fmt.Fprintln(b, indent+st.warn.Render(pruneSize(p.overBudget, exact)+" over budget after cleanup"))
	}
	if p.interrupted > 0 {
		fmt.Fprintln(b, indent+st.bad.Render("Interrupted on "+count(p.interrupted, p.unit))+". Run the preview again.")
	}
	if p.partial {
		fmt.Fprintln(b, indent+st.warn.Render("Partial cleanup · some entries could not be removed"))
	}
}

func (p pruneSummary) writeScope(b *strings.Builder) {
	st := cliStyles
	fmt.Fprintln(b, "\n  "+st.warn.Render("Remove")+"  "+p.remove)
	if p.note != "" {
		fmt.Fprintln(b, "          "+st.dim.Render(p.note))
	}
	fmt.Fprintln(b, "  "+st.ok.Render("Keep")+"    "+p.keep)
	if p.unit != pruneLog {
		fmt.Fprintln(b, "  "+st.accent.Render("Apply")+"   Rerun with "+st.bold.Render("--delete")+" and omit --dry-run")
	}
}

func pruneSize(n int64, exact bool) string {
	if exact || n == 0 {
		return commas(n) + " bytes"
	}

	return diskSize(false)(n)
}

func pruneSavings(n int64, exact bool) string {
	if n == 0 {
		return cliStyles.dim.Render("0 bytes")
	}

	return cliStyles.ok.Bold(true).Render(pruneSize(n, exact))
}
