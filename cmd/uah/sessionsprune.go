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
	subPrune       = "prune"
	pruneBytes     = "BYTES"
	flagBudget     = "budget"
	flagOlderThan  = "older-than"
	flagDelete     = "delete"
	flagScratch    = "scratch"
	flagUsageItems = "usage-items"
)

func sessionsPruneCommand(stateDir, jsonFlag cli.Flag) *cli.Command {
	return &cli.Command{
		Name:  subPrune,
		Usage: "preview or prune managed Go caches, idle scratch or repeated usage details",
		Description: "Preview by default. Only --delete removes anything.\n" +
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
			"logs. Messages, tool estimates and totals stay. All ages unless --older-than is set.\n" +
			"Files are replaced individually. Rerun after interruption to finish.",
		Flags: []cli.Flag{
			stateDir, jsonFlag,
			&cli.BoolFlag{Name: "caches", Usage: "target managed build caches"},
			&cli.BoolFlag{Name: flagScratch, Usage: "target the scratch directories of idle sessions"},
			&cli.BoolFlag{Name: flagUsageItems, Usage: "target repeated per-item usage in closed histories"},
			&cli.StringFlag{Name: flagOlderThan, Usage: "minimum idle time, e.g. 14d or 48h"},
			&cli.StringFlag{Name: flagBudget, Usage: "total cache payload limit, e.g. 2G, 512MiB or 0 bytes (--caches only)"},
			&cli.BoolFlag{Name: flagDryRun, Usage: "show what would be deleted (default)"},
			&cli.BoolFlag{Name: flagDelete, Usage: "delete the selected entries"},
			&cli.BoolFlag{Name: "bytes", Usage: "print exact byte counts (always used with --json)"},
		},
		OnUsageError: onUsageError,
		Action:       sessionsPrune,
	}
}

const pruneUsage = "usage: uah sessions prune --caches [--older-than 14d] [--budget 1G] [--dry-run | --delete]\n" +
	"       uah sessions prune --scratch [--older-than 14d] [--dry-run | --delete] (all sessions)\n" +
	"       uah sessions prune --usage-items [--older-than 14d] [--dry-run | --delete] (all sessions)"

func sessionsPrune(ctx context.Context, cmd *cli.Command) error {
	if cmd.Bool(flagUsageItems) {
		if cmd.Bool("caches") || cmd.Bool(flagScratch) || !allSessionPaths(cmd) {
			return cli.Exit(pruneUsage, exitUsage)
		}

		return sessionsPruneUsage(ctx, cmd)
	}
	if cmd.Bool("caches") == cmd.Bool(flagScratch) || !allSessionPaths(cmd) {
		return cli.Exit(pruneUsage, exitUsage)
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
	} else if writeErr := printCachePrune(report, cmd.Bool("bytes")); writeErr != nil {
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

func sessionsPruneUsage(ctx context.Context, cmd *cli.Command) error {
	age, err := pruneIdleAge(cmd, 0)
	if err != nil {
		return err
	}
	policy := session.UsagePolicy{Delete: cmd.Bool(flagDelete), OlderThan: age}
	report, err := session.PruneUsage(ctx, cmd.String("state-dir"), policy)
	if err != nil && len(report.Logs) == 0 {
		return err
	}
	if cmd.Bool(flagJSON) {
		if writeErr := writeJSON(os.Stdout, report); writeErr != nil {
			return writeErr
		}
	} else if writeErr := printUsagePrune(report, cmd.Bool("bytes")); writeErr != nil {
		return writeErr
	}

	return err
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
	} else if writeErr := printScratchPrune(report, cmd.Bool("bytes")); writeErr != nil {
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

func printCachePrune(report session.CachePrune, exact bool) error {
	size := diskSize(exact)
	var t table
	unit := "SIZE"
	if exact {
		unit = pruneBytes
	}
	t.header("ACTION", "KIND", "LAST USED", unit, "REASON", "PATH IN STATE DIRECTORY")
	t.alignRight(3)
	for _, item := range report.Caches {
		t.row(nil, item.Action, item.Kind, ago(item.LastUsed), size(item.Bytes), item.Reason, item.Path)
	}
	if err := t.write(os.Stdout); err != nil {
		return err
	}
	if report.DryRun {
		fmt.Printf("Preview. Would delete %s of %s in managed caches. Use --delete to apply.\n", size(report.Selected), size(report.Managed))
	} else {
		fmt.Printf("Deleted %s of %s in managed caches.\n", size(report.Removed), size(report.Managed))
	}
	if report.OverBudget > 0 {
		fmt.Printf("Remaining over budget by %s.\n", size(report.OverBudget))
	}

	return nil
}

func printScratchPrune(report session.ScratchPrune, exact bool) error {
	size := diskSize(exact)
	var t table
	unit := "SIZE"
	if exact {
		unit = pruneBytes
	}
	t.header("ACTION", "LAST USED", unit, "REASON", "PATH IN STATE DIRECTORY")
	t.alignRight(2)
	for _, item := range report.Items {
		t.row(nil, item.Action, ago(item.LastUsed), size(item.Bytes), item.Reason, item.Path)
	}
	if err := t.write(os.Stdout); err != nil {
		return err
	}
	if report.DryRun {
		fmt.Printf("Preview. Would delete %s of %s in session scratch. Use --delete to apply.\n", size(report.Selected), size(report.Scratch))
	} else {
		fmt.Printf("Deleted %s of %s in session scratch.\n", size(report.Removed), size(report.Scratch))
	}

	return nil
}

func printUsagePrune(report session.UsagePrune, exact bool) error {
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
	if err := t.write(os.Stdout); err != nil {
		return err
	}
	if report.DryRun {
		fmt.Printf("Preview. Would reclaim %s from per-item usage. Use --delete to apply.\n", size(report.Selected))
	} else {
		fmt.Printf("Reclaimed %s from per-item usage.\n", size(report.Removed))
	}

	return nil
}
