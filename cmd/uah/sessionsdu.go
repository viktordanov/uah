package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"

	"github.com/dustin/go-humanize"
	"github.com/urfave/cli/v3"

	"github.com/viktordanov/uah/internal/session"
)

const subDU = "du"

func sessionsDUCommand(stateDir, jsonFlag cli.Flag) *cli.Command {
	return &cli.Command{
		Name:  subDU,
		Usage: "show disk usage across all sessions, largest first",
		Description: "Count regular files in sessions/, runs/, and images/ without changing the state directory.\n" +
			"Each subagent has its own row. Shared covers images used by several sessions, hard links,\n" +
			"and files with no known owner. Legacy lists scratch go-build directories by name only.\n" +
			"Sizes are logical file lengths. Neither managed nor legacy sizes promise reclaimable space.",
		Flags: []cli.Flag{
			stateDir, jsonFlag,
			&cli.BoolFlag{Name: "bytes", Usage: "print exact byte counts (always used with --json)"},
		},
		OnUsageError: onUsageError,
		Action:       sessionsDU,
	}
}

// Disk commands work across all sessions. Never silently ignore a filter.
func allSessionPaths(cmd *cli.Command) bool {
	filtered := cmd.IsSet(flagWorkspace) || cmd.Root().IsSet(flagWorkspace) || cmd.IsSet(flagSince) || cmd.IsSet("search")

	return !cmd.Args().Present() && cmd.String("state-dir") != "" && !filtered && !cmd.IsSet("session") && !cmd.IsSet(flagSessionID)
}

func sessionsDU(ctx context.Context, cmd *cli.Command) error {
	if !allSessionPaths(cmd) {
		return cli.Exit("usage: uah sessions du [--state-dir dir] [--bytes] [--json] (all sessions)", exitUsage)
	}
	stateDir, err := filepath.Abs(cmd.String("state-dir"))
	if err != nil {
		return fmt.Errorf("failed to resolve state dir: %w", err)
	}
	report, err := session.DiskUsage(ctx, stateDir)
	if err != nil {
		return err
	}
	if cmd.Bool(flagJSON) {
		return writeJSON(os.Stdout, report)
	}

	return printDiskUsage(report, cmd.Bool("bytes"))
}

func diskSize(exact bool) func(int64) string {
	return func(n int64) string {
		if exact || n == 0 {
			return strconv.FormatInt(n, 10)
		}

		return humanize.IBytes(uint64(n))
	}
}

func printDiskUsage(report session.DiskReport, exact bool) error {
	size := diskSize(exact)
	var t table
	t.header("SESSION", "PARENT", "ACTIVE", "TOTAL", "HISTORY", "RUNS", "TOOLS", "IMAGES", "MANAGED", "LEGACY", "SCRATCH", "OTHER")
	t.alignRight(3, 4, 5, 6, 7, 8, 9, 10, 11)
	row := func(id, parent, active string, b session.DiskBytes) {
		t.row(nil, id, parent, active, size(b.Total), size(b.Transcript), size(b.Runs), size(b.Tools),
			size(b.Images), size(b.Managed), size(b.Legacy), size(b.Scratch), size(b.Other))
	}
	for _, entry := range report.Sessions {
		row(short(entry.ID), short(entry.Parent), ago(entry.LastActivity), entry.Bytes)
	}
	if report.Shared.Total > 0 {
		row("Shared", "", "", report.Shared)
	}
	row("Total", "", "", report.Total)
	if report.Skipped > 0 {
		fmt.Fprintf(os.Stderr, "uah: skipped %d symlinks or special files\n", report.Skipped)
	}

	return t.write(os.Stdout)
}
