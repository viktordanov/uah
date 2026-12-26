# Make and verify a change

<!-- memoria:export id="summary" -->
Start with one observable behavior. Keep the failing example, fix it in the package that owns it and run the same check on the final revision.
<!-- /memoria:export -->

Read the [local rules](../ledger/AGENT-RULES.md) for checkout, privacy and commit boundaries. Use the [turn trace](../architecture/README.md) to choose the smallest relevant test.

## Test the change

- For model input, script [fakellm](../../testing/fakellm/fakellm.go) and inspect the captured request. For session events, use [harnesstest](../../testing/harnesstest/harnesstest.go). For a display bug, exercise the reducer and rendered lines.
- Isolate tests with `harnesstest.IsolatedMain`. For manual probes, set `UAH_HOME` on that invocation only. Use synthetic sessions for deletion tests. Leave shared caches and user data alone.
- Run a focused check while editing, for example `go test -race -count=1 -run '^TestPreparedContextTransitions$' ./internal/engine/embedded`. Compare the same fixture before and after a performance change. Use the [performance record](../design/performance.md) to choose a baseline. For work that scales with the number of agents, [compare concurrent processes](../../tools/perf/README.md#compare-concurrent-processes) and record both idle memory and active CPU.
- A [new setting](../../internal/config/newsettings.go) also needs the configuration reference, task guide, README and built-in customization skill. Run [`TestNewSettingsCoverNewKeys`](../../internal/config/newsettings_internal_test.go). Keep examples identical to the reference. Leave user configuration untouched. Keep local module replacements on the experiment branch.

## Finish and hand off

1. Inspect `git diff <base>...HEAD`, uncommitted changes and `git log --format=%s <base>..HEAD`. For implementation work, [write a review brief](skills/review-brief/SKILL.md) and run `UAH_HOME="${S:?set S to the job directory}/home-review" uah review --base main - < "$S/brief.md"` on the final branch at normal effort, without `--fast`. Follow the [review rounds](../ledger/AGENT-RULES.md#review-rounds) for what to fix and when to stop. Explain skipped findings and report any remaining gap.
2. Run `scripts/memoria-pin review`. Follow the [packet procedure](../documentation/memoria.md#review-loop) in dependency order. Save packets outside the repository. Refresh the packet after any edit. Commit the generated `memoria.lock` with the change.
3. Before merging, run the full race suite, native lint and documentation check below. Use `SHELL=/bin/bash go test -race ./...` for the shell fixtures and follow the [build cache rules](../ledger/AGENT-RULES.md#build-caches). Verify `go build ./...` and `git merge-tree --write-tree <base> HEAD` on the tested revision.
4. Keep one change per commit, e.g. `fix(session): keep the queue ordered`. Record the branch, tested commit, behavior, checks, anything unverified and the next concrete action. Only merge or push when authorized. After a push to `main`, run `scripts/ci-wait` in the background; CI does not run on a push to another branch. Record local verification, integration and publication separately.

<!-- memoria:import src="../../README.md#development-commands" -->
```sh
go run ./cmd/uah --version   # build and run
go test -race ./...          # unit and end-to-end tests
go test -race -short ./...   # the same without the slow ones (backoff waits, built runners, the bench dry run)
scripts/lint                 # lint for Linux and macOS with CI's golangci-lint version
scripts/memoria-pin check    # check docs with the CI version of Memoria (Python 3)
```
<!-- /memoria:import -->
