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
	subPrune      = "prune"
	flagBudget    = "budget"
	flagOlderThan = "older-than"
	flagDelete    = "delete"
)

func sessionsPruneCommand(stateDir, jsonFlag cli.Flag) *cli.Command {
	return &cli.Command{
		Name:  subPrune,
		Usage: "preview or delete cold managed Go cache entries across all sessions",
		Description: "Preview by default. Only --delete removes verified build outputs.\n" +
			"With no age or budget, keep the last 14 days. A budget alone considers all ages,\n" +
			"oldest first. Give both to restrict eviction to caches older than the cutoff.\n" +
			"Sessions, unknown files, pinned caches and legacy scratch are always kept.",
		Flags: []cli.Flag{
			stateDir, jsonFlag,
			&cli.BoolFlag{Name: "caches", Usage: "target managed build caches (required)"},
			&cli.StringFlag{Name: flagOlderThan, Usage: "minimum idle time, e.g. 14d or 48h"},
			&cli.StringFlag{Name: flagBudget, Usage: "total cache payload limit, e.g. 2G, 512MiB or 0 bytes"},
			&cli.BoolFlag{Name: flagDryRun, Usage: "show what would be deleted (default)"},
			&cli.BoolFlag{Name: flagDelete, Usage: "delete the selected cache entries"},
			&cli.BoolFlag{Name: "bytes", Usage: "print exact byte counts (always used with --json)"},
		},
		OnUsageError: onUsageError,
		Action:       sessionsPrune,
	}
}

func sessionsPrune(ctx context.Context, cmd *cli.Command) error {
	if !cmd.Bool("caches") || !allSessionPaths(cmd) {
		return cli.Exit("usage: uah sessions prune --caches [--older-than 14d] [--budget 1G] [--dry-run | --delete] (all sessions)", exitUsage)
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
		unit = "BYTES"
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
