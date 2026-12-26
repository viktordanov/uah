# Job caches and review briefs

## Keep the build cache for one job

Before the first build, create a private scratch directory `S` outside the workspace and `/tmp`. Use its absolute, physical path in each build shell, including a [release worktree](../releasing.md#3-check-the-release-candidate) for the same job.

```sh
export GOCACHE="${S:?set S to the job directory}/build"
export GOLANGCI_LINT_CACHE="$S/lint"
mkdir -p "$S/tmp"
export TMPDIR="$S/tmp"
```

Keep these caches through retries and any planned publication. Give each probe its own disposable `UAH_HOME`. Run the required checks again on a changed candidate, including `go test -race -count=1 ./...`. Once the last process exits and no follow-up is expected, remove only the job’s disposable files. Leave shared caches alone.

## Scope the review

Give the reviewer the behavior at risk, changed paths and a small before/after table from the tests you ran. Include the revision, reproduction command, expected result and any gaps. Omit private data and raw logs.

```sh
UAH_HOME="${S:?set S to the job directory}/home-review" uah review --base main - < "$S/brief.md"
```

For example, compare the two CLI builds with `--generate-shell-completion` appended to each input. Point to `TestCompletionFlagChoices` in `cmd/uah/completion_test.go`.

| Input | Before | Expected and observed after |
| --- | --- | --- |
| `sessions prune --` | Unrelated model flags | 12 applicable flags |
| `sessions prune --scratch --` | Unrelated cache flags | 8 flags, including `--bytes` |

Close the brief with a concrete question and scope. For example, “Can filtering hide a repeatable flag such as `mcp add --env`? Start with the diff. Follow callers or repeat completed checks only to investigate a specific risk. Give a failing input and file location for each finding.”

Keep the [review limits and verification steps](changes.md#finish-and-hand-off).
