# uah v1.24.0 · release draft

**Release candidate.** [Procedure](../releasing.md) · [Evidence](192-runtime-integration/release-checks.md)

- [x] Compared with v1.23.3. Includes #19, #20, #21, the runtime and opt-in MCP discovery. Verified uah-core v0.14.0 as the sole runtime module. Plugins and MCP background jobs stay out.
- [x] Drafted the changelog, rechecked the 16-worker comparison and rendered the 1.24 title.
- [ ] Reconcile the final diff and defaults. Record the candidate commit and run preflight, build, tests, lint, Memoria, affected benchmarks and the host archive check.
- [ ] Publication approved. Verify main CI, documentation and any agentbench run on that commit.
- [ ] Verify the tag, published body, four archives and checksums.
- [ ] Test and publish Homebrew. Build and stage the AUR update for owner signing.
- [ ] Record results and package status in the ledger. Replace draft links, delete this file, recheck Memoria and clean owned scratch.

<!-- release-notes -->

## Conversations

- **Ask a side question without steering the main run.** Try `/btw why did you choose that approach?` and ask follow-ups in the panel. Esc or Ctrl+C cancels the reply and forgets the chat. The panel holds up to six exchanges in memory, has no tools and cannot be resumed or forked. Nothing from it goes into your saved session, prompt history or next main request. Your current model receives the question, a short snapshot of the conversation and any follow-ups. Provider usage and retention rules apply.
- **Prepare a summary while the agent keeps working.** Try `UAH_BACKGROUND_COMPACTION=on uah`. At the defaults, preparation can start at 75% of the context window. At 90%, uah can use a matching summary and keep new messages and tool results in order. This is off by default. Even a discarded summary can cost tokens.

## Sessions and display

- **Keep more long sessions open.** With 16 simultaneous sessions of 10,002 records each, idle memory after two answers fell from 1,394 to 415 MiB and total CPU time from 12.05 to 8.54 seconds in a local comparison with v1.23.3. Short sessions saw smaller memory savings.
- **Browse long histories with fewer messages in memory.** uah keeps nearby pages and releases distant ones. Jumping to an older search result can take an extra read. Streaming answers reuse unchanged Markdown rows. An indented blank line at the end of a code block no longer crashes the renderer.
- **Resume interrupted commands without silently repeating them.** If a shell command may already have run, recovery reports an unknown outcome. Check its effect before retrying. Completed tool results survive a restart.
- **Avoid sending the same project instructions twice.** Opening the same workspace through a second path no longer repeats included instructions just because their displayed path changed.

## Computer Use

- **Find a Mac app without approving access to its contents.** With `uah --computer-use`, `list_apps` returns names, IDs and running status without a separate prompt. The list hides usage ranking and excludes the desktop plugin’s manual. Each app still requires consent. (#19)
- **See which command wants desktop access before it runs.** A foreground Bash command has to request `computer_use: true` and explain why. Workspace and read-only modes ask you before launch. Auto sends the request to the reviewer. YOLO skips the script prompt. Only you can approve access to an app, and existing grants still apply. (#20, #21)
- **Auto asks you about desktop scripts it flags as hard to inspect.** Examples include downloaded code and `eval`. If a file the reviewer read through `read_file` changes or resolves elsewhere before launch, uah refuses the command. After `/clear` or a rewind, Auto asks you about desktop scripts while that session stays open. (#21)
- **Spot hidden characters in approval prompts.** Control characters and text direction changes appear as escapes so you can see what you’re approving.

## Scripts

- **Run a goal to completion from a script.** `uah exec --goal -o answer.md "Fix the failing tests"` prints and saves the final answer once. A paused, stalled or budget-limited goal exits with status 1 and no success answer. A closed output pipe preserves a completed answer file.
- **Pipe text into a prompt or review.** `git diff | uah exec --last - "Summarize this diff"` appends the diff to the prompt. `uah review --uncommitted - < acceptance.md` reads review instructions once. `--stdin` keeps its line-by-line behavior.
- **Choose whether a run can use subagents.** Pass `--subagents on` or `--subagents off` to `uah exec`. Tool policy and depth limits still apply. JSON events now include child tool calls, hooks, tool bridge calls and background shell updates.

## MCP and providers

- **Keep large MCP tool lists out of the initial request.** Set `defer_servers = ["docs"]` under `[tool_search]` in your configuration, replacing `docs` with the server name. Compatible OpenAI and Codex models can retrieve up to eight matching tools at a time. Search is off by default. Models without confirmed support still receive definitions directly.
- **Keep using your usual approvals.** Tool search changes which definitions the model sees up front. It can add a round trip, and servers still start normally. Naming the server in your prompt keeps its eligible tools directly available. [Tool search settings](https://github.com/viktordanov/uah/blob/v1.24.0/docs/configuration.md#64-tool-search-tool_search)
- **Avoid repeating a tool call when a server drops its reply.** uah retires a lost connection and lets a later call wait for a restart. Only an explicit expired HTTP session gets one retry.
- **Use the same runtime in uah and the standalone runner.** The supervisor and runner now ship together in [uah-core v0.14.0](https://github.com/viktordanov/uah-core/releases/tag/v0.14.0). The embedded client and the runner share provider defaults. The same event types, locks and records serve both paths. Go callers can move `core`, `harness` and `stream` imports from `github.com/viktordanov/uagent/` to `github.com/viktordanov/uah-core/run/`.

## Benchmarks

- **Long sessions left more memory available for other agents.** The 16-worker test used 70% less memory at idle after the second answer and 29% less CPU through exit. Both builds sent identical requests to a scripted server.
- **Resuming and forking long histories took less work.** In a separate study, time to the first model request fell from 278 to 194 ms and a full fork allocated 782 MiB, down from 1,301 MiB. Time to first paint stayed near 34 ms.

These are local measurements on an Apple M4 Max running Go 1.27.5. The tests used synthetic histories, two Go processors per worker and local responders. Live model speed and costs will vary. Each comparison below names its own builds. A single value means the two results agree at the precision shown.

<details>
<summary><strong>16 simultaneous agents · v1.23.3 → 1.24 preview</strong></summary>

Each headless process resumed a private copy of the same session, answered two prompts and remained open for two seconds after each reply. The table shows medians of four groups per build. Each group ran 16 processes. Memory is the sum of their macOS physical footprints. Peak samples can miss brief spikes. CPU excludes the driver and local HTTP server. Latency ends when the last worker answers.

| All 16 workers | 10,002 records each | 108 records each |
| --- | ---: | ---: |
| Before the first prompt, MiB | 362.6 → 327.4 | 286.2 → 251.4 |
| Idle after one answer, MiB | 1,173.1 → 408.9 | 339.8 → 299.2 |
| Idle after two answers, MiB | 1,394.2 → 415.2 | 347.8 → 310.3 |
| Peak during first turn, MiB | 2,472.7 → 1,663.8 | 349.0 → 305.9 |
| Peak during second turn, MiB | 3,049.3 → 1,698.4 | 372.6 → 320.9 |
| Total CPU through exit, s | 12.05 → 8.54 | 2.13 → 1.82 |
| First prompt to last answer, ms | 555.1 → 426.9 | 198.8 → 177.0 |
| Second prompt to last answer, ms | 599.3 → 427.4 | 177.9 → 142.0 |

The builds were v1.23.3 (`1eaf6ca2`) and `1eaf4494` including #19 and #20. Request hashes matched by worker and turn in all eight groups at each size. Small timing differences are sensitive to background load.

[Worker samples](https://github.com/viktordanov/uah/blob/v1.24.0/docs/ledger/192-runtime-integration/trial/release-recheck.csv) · [Earlier independent comparison](https://github.com/viktordanov/uah/blob/v1.24.0/docs/ledger/192-runtime-integration/release-checks.md#from-v1233-to-the-combined-preview) · [Repeat the test](https://github.com/viktordanov/uah/blob/v1.24.0/tools/perf/README.md#compare-concurrent-processes)

</details>

<details>
<summary><strong>22 application scenarios · elapsed time, allocation and peak heap</strong></summary>

This study compares the start of the runtime work (`1eaf9e32`) with the pinned build (`1eafbf5f`). Each cell uses the median of four group medians per build, three executions per group on a shared recording. Small, medium and large sessions had 108, 1,995 and 10,002 records. Elapsed time includes deliberate waits. Allocated bytes accumulate over the scenario. The peak is sampled.

| Scenario | Elapsed ms | Allocated MiB | Peak heap MiB |
| --- | ---: | ---: | ---: |
| `load/small` | 68.2 → 65.1 | 5.90 → 4.65 | 8.39 → 7.16 |
| `load/medium` | 114.3 → 96.2 | 53.50 → 28.98 | 34.71 → 24.04 |
| `load/large` | 298.3 → 219.3 | 256.31 → 133.01 | 145.08 → 80.26 |
| `tui/small` | 1,412.6 → 1,408.9 | 5.00 → 3.32 | 7.21 → 6.48 |
| `tui/medium` | 1,410.8 → 1,399.4 | 12.76 → 7.22 | 10.41 → 8.35 |
| `tui/large` | 1,434.1 → 1,433.7 | 13.25 → 7.77 | 10.13 → 8.60 |
| `turn/small` | 298.5 → 294.0 | 12.54 → 10.32 | 10.99 → 9.78 |
| `turn/medium` | 376.2 → 337.4 | 78.41 → 41.68 | 44.11 → 26.14 |
| `turn/large` | 586.3 → 501.1 | 360.84 → 178.80 | 180.05 → 99.53 |
| `spawn/small` | 130.6 → 128.7 | 15.18 → 13.50 | 29.55 → 13.71 |
| `spawn/medium` | 263.1 → 243.6 | 154.73 → 122.48 | 82.51 → 64.55 |
| `spawn/large` | 781.1 → 712.8 | 748.74 → 586.66 | 327.41 → 261.04 |
| `fork/small` | 170.2 → 169.7 | 20.43 → 16.11 | 30.35 → 13.72 |
| `fork/medium` | 345.8 → 305.4 | 265.36 → 161.52 | 109.29 → 80.02 |
| `fork/large` | 1,078.9 → 902.1 | 1,301.22 → 782.29 | 482.94 → 366.85 |
| `memory/small` | 2,158.1 → 2,157.1 | 24.09 → 18.32 | 12.36 → 10.75 |
| `memory/medium` | 2,272.6 → 2,225.2 | 148.70 → 74.33 | 46.56 → 27.65 |
| `memory/large` | 2,813.0 → 2,569.7 | 683.20 → 313.31 | 188.46 → 111.38 |
| `tui-turn/small` | 353.5 → 341.9 | 13.22 → 10.67 | 11.36 → 10.28 |
| `idle/tui` | 3,001.1 → 3,000.9 | 0.00 | — |
| `agents/small` | 292.8 → 289.4 | 32.63 → 27.15 | 20.76 → 18.00 |
| `leak/5-runs` | 490.5 → 487.2 | 35.82 → 28.18 | 16.90 → 13.75 |

On the large recording, the four-request turn took 581 → 495 ms. Both builds sent 78.77 MiB and appended 53 records. After three turns and garbage collection, the extra live heap above an open session fell from 31.64 to 0.37 MiB. The idle TUI emitted zero bytes and drew no frames. The five-run cleanup check left no extra goroutines or connections.

The matched medians triggered no regression alerts. Short-session CPU and wakeup differences varied on repetition. The long transcript’s first paint stayed at 34 ms.

[All 430 metrics](https://github.com/viktordanov/uah/blob/v1.24.0/docs/ledger/192-runtime-integration/trial/release-scenarios.csv) · [Controls and alert investigation](https://github.com/viktordanov/uah/blob/v1.24.0/docs/ledger/192-runtime-integration/release-checks.md#checking-the-initial-alerts) · [Method](https://github.com/viktordanov/uah/blob/v1.24.0/docs/ledger/192-runtime-integration/trial/method.md#release-pin-comparison)

</details>

<details>
<summary><strong>Cold and warm resume · time to the first visible answer</strong></summary>

The early runtime study compared `1eaf9e32` → `1eafb061`. Each row shows milliseconds from submit to the first visible text, with 30 pairs per build. Cold means the first submit after opening a session. Warm means a follow-up on the same connection. The local responder waited 50 ms before streaming. The display refreshed at 30 Hz.

| First visible answer | Cold p50 | Cold p95 | Warm p50 | Warm p95 |
| --- | ---: | ---: | ---: | ---: |
| WebSocket | 102.6 → 103.3 | 103.9 → 105.3 | 103.1 → 103.0 | 139.4 → 117.0 |
| WebSocket with 150 ms delay | 265.2 → 263.8 | 268.7 → 267.2 | 114.4 → 113.3 | 118.8 → 116.0 |
| HTTP | 103.9 → 103.7 | 105.1 → 104.6 | 104.2 → 102.8 | 138.9 → 137.7 |
| HTTP after rejected upgrade | 103.1 → 103.8 | 104.4 → 105.3 | 136.6 → 103.1 | 139.3 → 139.2 |
| Compacted with checkpoint | 114.8 → 114.4 | 116.0 → 117.1 | 138.1 → 137.6 | 139.3 → 139.1 |
| Compacted, full replay | 299.3 → 242.7 | 306.6 → 257.3 | 309.0 → 245.8 | 323.3 → 271.6 |

All 360 pairs reused the connection for the follow-up. Restoring a compacted session by replaying the log showed the clearest saving. With an intact checkpoint, median time changed little. Neither login nor cold disk cache was timed.

[Resume samples](https://github.com/viktordanov/uah/blob/v1.24.0/docs/ledger/192-runtime-integration/trial/resume.csv) · [How time was measured](https://github.com/viktordanov/uah/blob/v1.24.0/docs/ledger/192-runtime-integration/results.md#first-visible-answer)

</details>

<details>
<summary><strong>Transcript browsing and background compaction</strong></summary>

The same early builds opened identical histories, searched them, visited every 32nd match and returned to the latest message. The table shows medians of five processes per size and build. Search results and sampled frames matched. Distant jumps took longer because uah read evicted pages again.

| Transcript browsing | 197 runs | 1,962 runs |
| --- | ---: | ---: |
| Most items held at once | 4,122 → 2,691 | 41,187 → 2,746 |
| Heap held at the tail, MB | 4.96 → 2.49 | 39.55 → 3.30 |
| Peak process RSS, MB | 50.58 → 48.79 | 142.10 → 50.84 |
| Cumulative allocation, MB | 74.11 → 65.18 | 678.54 → 525.66 |
| Time to first view, ms | 14.93 → 14.38 | 14.43 → 13.64 |
| Search, ms | 113.6 → 109.9 | 843.3 → 813.6 |
| Redraw p95, µs | 196 → 131 | 171 → 138 |
| Distant jump p50, ms | 0.19 → 12.92 | 0.20 → 12.71 |
| Distant jump p95, ms | 0.215 → 15.233 | 0.228 → 13.415 |

With background preparation off → on, the following waits ran from the end of a tool call to the next foreground model request. The responder used scripted delays. Each cell covers five observations.

| Summary state | Wait after tool, ms | Requests | Peak heap, MB |
| --- | ---: | ---: | ---: |
| Ready | 140.0 → 20.7 | 4 | 5.91 → 6.11 |
| Still running | 280.7 → 128.4 | 4 | 5.86 → 5.99 |
| Run ended early | 0.0 | 2 → 3 | 5.50 → 5.53 |

When the run ended early, the unused summary cost one extra model request. That tradeoff is why preparation is opt-in.

[History samples](https://github.com/viktordanov/uah/blob/v1.24.0/docs/ledger/192-runtime-integration/trial/history.csv) · [Compaction samples](https://github.com/viktordanov/uah/blob/v1.24.0/docs/ledger/192-runtime-integration/trial/compaction.csv) · [Side chat tests](https://github.com/viktordanov/uah/blob/v1.24.0/docs/ledger/192-runtime-integration/results.md#side-conversations)

</details>

<details>
<summary><strong>12 standalone library benchmarks · uah-core v0.12.0 → v0.13.0</strong></summary>

Each value is the median of five measurements per version. Request and WebSocket sizes count turns. Resuming 1,000 rounds used about half as many allocated bytes. Some short request encodings took up to 12% longer. WebSocket allocation counts stayed the same.

| Operation | ms/op | Bytes/op | Allocations/op |
| --- | ---: | ---: | ---: |
| Resume, 100 rounds | 7.593 → 7.221 | 1,539,306 → 795,405 | 3,997 → 2,988 |
| Resume, 1,000 rounds | 18.510 → 12.280 | 14,946,596 → 7,498,917 | 39,230 → 29,210 |
| Resume, 90 runs | 140.070 → 72.149 | 148,592,280 → 104,527,506 | 245,713 → 174,633 |
| Request, 100 plain | 1.142 → 1.131 | 3,196,289 → 3,179,877 | 2,721 → 2,705 |
| Request, 100 with extensions | 1.112 → 1.225 | 3,197,769 → 3,203,620 | 2,731 → 2,715 |
| Request, 100 incremental | 0.588 → 0.659 | 1,574,983 → 1,554,870 | 130 → 131 |
| Request, 1,000 plain | 10.266 → 10.901 | 31,445,520 → 31,437,519 | 26,114 → 26,112 |
| Request, 1,000 with extensions | 10.664 → 10.717 | 31,446,282 → 31,455,276 | 26,125 → 26,121 |
| Request, 1,000 incremental | 5.458 → 5.567 | 15,173,812 → 15,043,190 | 132 → 135 |
| WebSocket, 100 | 0.735 → 0.776 | 83,789 → 83,764 | 61 |
| WebSocket, 500 | 3.735 → 3.912 | 291,223 → 291,296 | 65 |
| SSE framing | 0.023 → 0.021 | 51,808 | 265 |

[Core samples](https://github.com/viktordanov/uah/blob/v1.24.0/docs/ledger/192-runtime-integration/trial/release-core.csv) · [Reproduction steps](https://github.com/viktordanov/uah/blob/v1.24.0/docs/ledger/192-runtime-integration/measurement.md#repeat-the-measurement) · [Allocation trials](https://github.com/viktordanov/uah/blob/v1.24.0/docs/design/P12-allocations/README.md) · [Concurrent worker trials](https://github.com/viktordanov/uah/blob/v1.24.0/docs/design/P16-scale/README.md)

</details>

<details>
<summary><strong>MCP discovery · request size, lookup cost and tradeoffs</strong></summary>

With 512 extra tools, the initial serialized `tools` array went from 534 definitions and 118,048 bytes to 10 definitions and 5,906 bytes with search enabled. That’s 95% fewer bytes in that field. Returning one matching tool added 487 bytes to the next input and took another model round trip. This measures the field alone. Actual token use and latency depend on the task.

For a separate local comparison of the shared catalog, both builds used the upgraded SDK. The baseline was `1eaf9de8`. The following operations used 512 ready tools and excluded server calls.

| Local operation | ns/op | Bytes/op | Allocations/op |
| --- | ---: | ---: | ---: |
| Offer tools | 17,962 → 13,088 | 102,317 → 53,323 | 40 → 31 |
| Look up a policy | 19,924 → 111 | 102,285 → 128 | 40 → 1 |
| Describe a tool in a script | 15,423 → 73 | 53,224 → 48 | 38 → 1 |

A broad search across 4,096 matching descriptions allocated 456 bytes per query, down from 357,968 bytes in the first prototype. It took 0.45 ms, up from 0.30 ms. The change to a shared runtime left allocations within 0.1% across five matched resume cases. The sampled second-turn peak rose slightly in both worker tests.

[Local MCP and runtime results](https://github.com/viktordanov/uah/blob/v1.24.0/docs/ledger/196-runtime/measurements.md) · [Raw samples](https://github.com/viktordanov/uah/blob/v1.24.0/docs/ledger/196-runtime/measurements.json)

</details>

**Full Changelog** [v1.23.3...v1.24.0](https://github.com/viktordanov/uah/compare/v1.23.3...v1.24.0)
