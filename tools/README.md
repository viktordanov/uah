# Benchmarks and maintenance

<!-- memoria:export id="summary" -->
Use the performance harness to measure local costs and the agent benchmark to compare answers on coding tasks. The maintenance guides cover changes to models, API bindings and packages.
<!-- /memoria:export -->

## Choose a measurement

Use the [performance evidence](../docs/design/performance.md) to choose a comparable baseline. Start with the smallest check that answers your question. Run commands from the repository root unless a guide says otherwise.

| Question | Start here | Output |
| --- | --- | --- |
| What does the application cost with a scripted model? | [Performance](perf/README.md) · `go run ./tools/perf -sizes small -run '^load/small$'` | Timings, allocations and resource use in `tools/perf/results/` |
| What happens with many agents? | [Compare two binaries](perf/README.md#compare-concurrent-processes) on the same recorded inputs | Idle and peak memory and CPU time, with request hashes checked for equality |
| Which part of a turn got slower? | [Runtime benchmarks](perf/README.md#isolate-a-runtime-cost) for resume, shell commands and MCP | Go benchmark samples and allocations per operation |
| How well does the agent solve a coding task? | [Agent benchmark](agentbench/README.md#run-it) · `go run ./tools/agentbench -list` lists tasks offline. `-dry` validates the fixtures. | Live runs use model calls and write reports to `tools/agentbench/results/` |
| Which facts survive a summary? | [Compaction evaluation](../internal/compaction/README.md#measuring-compaction) on a selected recording | Tables of tokens freed, facts kept and cache effects |
| How does the provider account for compacted input? | [Request probe](compactprobe/README.md) uses real model calls | Raw exchanges in the compaction lab |
| What does the terminal spend rendering? | [Markdown](../docs/design/markdown.md#performance-budget-and-gates) · `go test -run '^$' -bench Markdown -benchmem ./internal/tui/render` | Go benchmark samples. The separate [framework comparison](../bench/tui/README.md) records the earlier design study. |

## Maintenance tools

| Change | Procedure |
| --- | --- |
| Compare Codex releases | [Upstream review](upstreamreview/README.md) checks two pinned snapshots against local changes offline. |
| Update available models and effort levels | [Refresh the bundled catalog](../internal/models/README.md#refresh-the-bundled-catalog). Preview the merge with an approved export before writing files. |
| Change a provider or the Responses API | [Core maintenance](https://github.com/viktordanov/uah-core/blob/main/CONTRIBUTING.md) covers provider defaults and [binding updates](https://github.com/viktordanov/uah-core/blob/main/third_party/openai-openapi/README.md). Check the runner and the [embedded host](../internal/engine/embedded/clients_test.go). |
| Rehearse a release | [Package preview](packagepreview/README.md) verifies four local archives and drafts notes, a Homebrew formula diff and a `PKGBUILD` offline. |
| Check documentation | [Memoria](../docs/documentation/memoria.md) · `scripts/memoria-pin check` uses the CI version. |

When adding a benchmark, document its input, whether it calls a model, how to run it and what to compare. Link the guide here.
