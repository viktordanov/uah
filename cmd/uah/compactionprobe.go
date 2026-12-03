package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/urfave/cli/v3"

	"github.com/viktordanov/uah/internal/compaction/evalrun"
	"github.com/viktordanov/uah/internal/home"
	"github.com/viktordanov/uah/internal/models"
)

// compactionProbeCommand is the hidden `uah compaction probe`: ledger item
// 164's real-call quality run (docs/ledger/164-compaction-quality/
// test-tree.md), on the lab's session copies only.
func compactionProbeCommand() *cli.Command {
	return &cli.Command{
		Name:      "probe",
		Usage:     "probe compacted sessions with real model calls, and judge the answers",
		ArgsUsage: "<plan.json>",
		Description: "Replays each session of the plan with each strategy (real summaries), cuts it after the planned\n" +
			"rounds, runs each probe with `uah exec` on a copy of the cut, builds references from the raw history,\n" +
			"and has a blind judge score the answers. Everything is saved under <lab>/probes/<plan name>/; a run\n" +
			"that stops goes on from what it saved. Prints numbers only. --v1 checks offline, against a fake\n" +
			"model, that each probe run sends the expected request, and calls no model.",
		Flags: []cli.Flag{
			&cli.StringFlag{Name: "lab", Usage: "the compaction lab", Value: filepath.Join(home.Dir(), "cache", "compaction-lab")},
			&cli.StringFlag{Name: "bin", Usage: "the uah binary the probes run (default: this one)"},
			&cli.BoolFlag{Name: "v1", Usage: "check offline that each probe run sends the expected request (no model calls)"},
			&cli.BoolFlag{Name: "v3", Usage: "judge 10 judged answers a second time, for V3"},
			&cli.BoolFlag{Name: "report", Usage: "only write the report from what the run saved"},
			&cli.StringSliceFlag{Name: "stage", Usage: "run only these stages: prepare, references, answers, judge (repeatable)"},
		},
		OnUsageError: onUsageError,
		Action:       compactionProbeAction,
	}
}

func compactionProbeAction(ctx context.Context, cmd *cli.Command) error {
	if cmd.Args().Len() != 1 {
		return cli.Exit("give one plan file", exitUsage)
	}
	plan, err := evalrun.LoadPlan(cmd.Args().First())
	if err != nil {
		return cli.Exit(err.Error(), exitUsage)
	}
	bin := cmd.String("bin")
	if bin == "" {
		if bin, err = os.Executable(); err != nil {
			return err
		}
	}
	lab := cmd.String("lab")
	opts := evalrun.ProbeOptions{Lab: lab, Bin: bin, Progress: os.Stderr, Stages: cmd.StringSlice("stage")}
	// The probe runs get the provider's model list the sessions saw, so a
	// model the bundled list lacks keeps its effort updates.
	if list := filepath.Join(models.CacheDir(home.Dir()), "openai-codex.json"); fileExists(list) {
		opts.Models = list
	}
	switch {
	case cmd.Bool("v1"):
		res, err := evalrun.ProbeV1(ctx, plan, opts)
		if err != nil {
			return err
		}
		evalrun.WriteV1(os.Stdout, res)

		return nil
	case cmd.Bool("report"):
		return evalrun.ProbeReport(plan, opts, os.Stdout)
	case cmd.Bool("v3"):
		return evalrun.ProbeV3(ctx, plan, opts)
	}
	if err := evalrun.RunProbes(ctx, plan, opts); err != nil {
		return err
	}
	fmt.Fprintln(os.Stderr, "report:", evalrun.ProbeDir(lab, plan)+"/report.md")

	return evalrun.ProbeReport(plan, opts, os.Stdout)
}

// fileExists reports whether path names a file that can be read.
func fileExists(path string) bool {
	_, err := os.Stat(path)

	return err == nil
}
