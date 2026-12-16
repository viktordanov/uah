# Make and verify a change

<!-- memoria:export id="summary" -->
Start with one observable behavior. Keep the failing example, fix it in the package that owns it and run the same check on the final revision.
<!-- /memoria:export -->

## Test the change

- For model input, script [fakellm](../../testing/fakellm/fakellm.go) and inspect the captured request. For session events, use [harnesstest](../../testing/harnesstest/harnesstest.go). For a display bug, exercise the reducer and rendered lines.
- Isolate tests with `harnesstest.IsolatedMain`. For manual probes, set `UAH_HOME` on that invocation only. Use synthetic sessions for deletion tests. Leave shared caches and user data alone.
- Run a focused check while editing, for example `go test -race -count=1 -run '^TestPreparedContextTransitions$' ./internal/engine/embedded`. Compare the same fixture before and after a performance change. For work that scales with the number of agents, [compare concurrent processes](../../tools/perf/README.md#compare-concurrent-processes) and record both idle memory and active CPU.
- A [new setting](../../internal/config/newsettings.go) also needs the configuration reference, task guide, README and built-in customization skill. Run [`TestNewSettingsCoverNewKeys`](../../internal/config/newsettings_internal_test.go). Keep local module replacements on the experiment branch.

## Finish and hand off

1. Check `git diff <base>...HEAD` and any uncommitted changes. Fix demonstrated regressions and record why any finding was skipped. Verify corrections locally. Stop at the agreed review limit. Record unrelated ideas separately.
2. Run `scripts/memoria-pin review`. Follow the [packet procedure](../documentation/memoria.md#review-loop) in dependency order. Save packets outside the repository. Refresh the packet after any edit. Commit the generated `memoria.lock` with the change.
3. Run the full race suite, native lint and documentation check below. On macOS also run `GOOS=linux golangci-lint run ./...`. Verify `go build ./...` and `git merge-tree --write-tree <base> HEAD` on the tested revision.
4. Keep one change per commit, e.g. `fix(session): keep the queue ordered`. Record the branch, tested commit, behavior, checks, anything unverified and the next concrete action. Distinguish a local merge from CI and publication.

<!-- memoria:import src="../../README.md#development-commands" -->
```sh
go run ./cmd/uah --version   # build and run
go test -race ./...          # unit and end-to-end tests
go test -race -short ./...   # the same without the slow ones (backoff waits, built runners, the bench dry run)
golangci-lint run ./...      # lint (golangci-lint v2.15.0)
scripts/memoria-pin check    # check docs with the CI version of Memoria (Python 3)
```
<!-- /memoria:import -->
