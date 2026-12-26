---
name: review-brief
description: Prepare a focused brief for uah review from an implementation diff and the checks already run.
---

# Write a review brief

Before running `uah review`, read the final diff against the base and collect the actual test results. Give the reviewer enough evidence to investigate gaps without reconstructing the test matrix.

Write `$S/brief.md` in the [job directory](../../../ledger/AGENT-RULES.md#build-caches).

1. Name the base, tested revision, changed paths and behavior at risk.
2. Give the reproduction command and a small before/after table. Separate expected and observed results when they differ. Mark failures and untested cases explicitly.
3. Ask a concrete question. Start the reviewer at the diff and ask them to follow callers or repeat completed checks only to investigate a specific risk. Request a failing input and file location for each finding.

For example, compare the CLI builds with `--generate-shell-completion` appended to each input. Point to `TestCompletionFlagChoices` in `cmd/uah/completion_test.go`.

| Input | Before | Expected and observed after |
| --- | --- | --- |
| `sessions prune --` | Unrelated model flags | 12 applicable flags |
| `sessions prune --scratch --` | Unrelated cache flags | 8 flags, including `--bytes` |

> After `mcp add --env A=B`, does completion still offer the repeatable `--env` flag?

Check the revision against `git rev-parse HEAD` and each observation against the test output. Omit private data and raw logs. Return the file to the [review step](../../changes.md#finish-and-hand-off).
