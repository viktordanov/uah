# UAH v1.24 local results

[Offline checks](README.md#repeat-the-offline-checks) · [What changed](#what-changed-in-core) · [Repeat the measurement](trial/method.md) · [Revisions](README.md#revisions-and-checks)

**The trial supported keeping the Go runtime separate.** On a 10,002-record session, submit to the first model request fell from 275 to 203 ms. The full fork scenario allocated 476 MiB less. Opening the transcript still took about 34 ms. The largest gains are in replay, writing a child history and sending long follow-ups. Short conversations showed little change.

For the integrated build, use the [release comparison](release-checks.md#final-comparison-with-v1233). These are local results from 2026-12-16 on an M4 Max with Go 1.27.5, two Go CPUs, AC power and a workspace-write sandbox. UAH `1eaf9e32` with uah-core v0.12.0 is the starting point. UAH `1eafb061` and core `1eafc93` use a temporary Go workspace. Both use uagent v0.10.0. The comparison includes the original product previews on both sides. The [updated preview](#current-main-and-checks) also includes the owner's Computer Use fix. The [released build](release-checks.md#application-release) includes later changes.

## Product performance

All 22 scenarios, 430 metric keys across them, record counts, run counts and request counts matched. The fresh [start](trial/rebase.json) and [candidate](trial/final.json) large logs differed in size, 40.24 and 37.23 MiB. The [balanced comparison](trial/paired.csv) used one recorded template. Each value below is the median of four group medians per build, three executions per group. Ranges show spread across groups. These are synthetic inputs. Time to first request excludes waiting for the model. Total allocation is cumulative and sampled peaks can miss spikes.

| Large workload | Start | Candidate | Change | Range across groups |
| --- | ---: | ---: | ---: | --- |
| Resume to first request, ms | 274.5 | 203.3 | −25.9% | 264.8–291.6 → 187.2–230.9 |
| Resume allocated, MiB | 309.1 | 207.4 | −32.9% | 309.1–309.1 → 207.2–207.6 |
| Resume peak heap, MiB | 165.0 | 135.5 | −17.9% | 165.0–165.0 → 132.9–137.5 |
| First paint, ms | 33.94 | 33.96 | +0.1% | 33.81–33.97 → 33.90–34.08 |
| Key to view p95, ms | 1.16 | 1.34 | +15.2% | 0.37–1.59 → 0.40–2.31 |
| Four-request turn, ms | 574.0 | 516.6 | −10.0% | 565.5–678.9 → 497.1–534.3 |
| Turn allocated, MiB | 557.9 | 397.2 | −28.8% | 557.8–558.0 → 397.0–397.2 |
| Parent reply to child request, ms | 492.1 | 385.1 | −21.7% | 488.1–551.3 → 362.7–401.0 |
| Whole fork, ms | 1,057.4 | 895.9 | −15.3% | 1,053.9–1,187.2 → 843.8–918.8 |
| Fork allocated, MiB | 1,307.2 | 831.6 | −36.4% | 1,307.0–1,307.6 → 831.4–832.1 |
| Fork peak heap, MiB | 477.2 | 399.9 | −16.2% | 460.3–486.0 → 379.8–401.4 |
| Memory scenario live heap, MiB | 33.6 | 33.5 | −0.3% | 33.6–33.6 → 33.5–33.5 |
| Memory scenario peak heap, MiB | 265.5 | 193.8 | −27.0% | 239.7–282.4 → 191.5–200.5 |

The large turn in both builds read a 40.273 MiB log across 197 runs and sent 78.762 MiB in four requests. CPU time fell from 253 to 181 ms on resume, 350 to 274 ms on a turn and 1,081 to 935 ms on a fork. The short session went from 55.7 to 56.4 ms to first request. Its allocations fell from 6.40 to 5.36 MiB. The scroll timing ranges overlap, so there is no clear scroll speed change.

### Two performance alerts

- The fresh comparison exited 3 on idle wakeups, 2.67 to 4.00 per second. In the repeated suite the medians were 3.83 and 3.67. Both emitted zero updates, views and terminal bytes while idle. Idle CPU was 0.106 and 0.087 ms per second.
- The balanced comparison exited 3 on active short-turn wakeups, 917 to 1,185. A [further 112 turns](trial/wakeups.csv) in isolation measured 899.5 and 888. Median elapsed time was 301 ms on both. It did not repeat above the threshold. Execution order and preceding scenarios may matter. Keep this as an observation.

All eight groups ended `leak/5-runs` with zero net goroutines and connections. An ordinary active turn can still have an idle HTTP connection at sampling time. Both TUI turn samples kept two goroutines while the UI was open.

### Where work moved

[Allocation and CPU profiles](trial/profile.txt) use separate single repetitions. Inclusive samples can overlap. They explain direction and do not reconcile exactly with the process counters.

- Shell state decoding on resume fell from 123.30 to 37.02 MB in the allocation sample. Reading log records now accounts for about 41% of the candidate sample.
- The fork encoder's replay path fell from 233.31 to 7.53 MB. The local model server accounted for 42.5% of the candidate's sampled fork allocations, including reading and decoding the requests. Keep the whole-workload numbers intact.

### Isolating fork and resume work

The separate [fork probe](trial/fork.csv) times `Engine.Fork` from parent read through child publication. Each group uses three observations. Both paths wrote 6,294 rows. Core reopened every child, with the triggering call excluded and no new provider requests. The remote compaction marker requires full history for this operation. It does not allow UAH to shorten the child log.

| Embedded fork only | Time, ms | Allocated, MB | Allocation change |
| --- | ---: | ---: | ---: |
| Full log | 163.99 → 114.34 | 315.27 → 60.72 | −80.7% |
| Remote compaction marker | 195.82 → 137.63 | 320.39 → 65.62 | −79.5% |

The [resume controls](trial/controls.csv) include a recent tool result. Timing starts at submit and stops at first request. Allocations cover the full measured open and turn. The compacted cases both send about 80 KB. They differ in whether the checkpoint is present. Start and candidate use the same control definitions.

| Resume and submit | Time, ms | Allocated, MB | Allocation change |
| --- | ---: | ---: | ---: |
| Short | 22.21 → 21.32 | 7.84 → 6.65 | −15.2% |
| One 2 MiB response | 25.09 → 22.22 | 41.57 → 35.31 | −15.1% |
| Long | 238.05 → 168.75 | 327.34 → 220.73 | −32.6% |
| Compacted with checkpoint | 41.53 → 41.81 | 11.98 → 11.65 | −2.8% |
| Same log without its checkpoint | 221.45 → 148.95 | 205.71 → 117.94 | −42.7% |

The valid checkpoint was already effective. Most of the saving applies when the runtime must read the full history. The primary table uses MiB. The smaller benchmark tables use decimal MB from Go's `B/op`.

### Command cost

Each warm turn executes `printf control-output` once or eight times. The control checks the exact number of tool results and the output marker. Eight commands share turn overhead. Their time is the total divided by eight. The isolated workspace sandbox launch was 17.56 → 18.02 ms, with overlapping ranges.

| Per command | Single, start → candidate | Eight together, start → candidate |
| --- | ---: | ---: |
| Wall time, ms | 79.27 → 79.68 | 32.16 → 31.97 |
| Process CPU, ms | 11.92 → 12.44 | 4.37 → 4.51 |
| Child CPU, ms | 24.72 → 24.7 | 17.99 → 18.35 |
| Session log bytes | 10,001 → 10,000 | 9,377 → 9,377 |
| Session records | 13 → 13 | 6.875 → 6.875 |
| Session syncs | 6 → 6 | 3.375 → 3.375 |

The tool span was 46.9 → 46.6 ms for one call and 223.8 → 222.7 ms for eight. The next request arrived about 0.6 ms after the last finish. There is no material launch or sync improvement here. UAH still writes each record before acknowledging it and groups syncs only where allowed. The large CLI turn's 28 → 27 syncs can vary with its 100 ms timer. No durability boundary was relaxed.

## Standalone and transport measurements

The [storage comparison](trial/storage.csv) used the same benchmark definitions against both library versions. Resume of a 90-run log spent 46% less time preparing the next run. Streaming the 1,000-round child cut allocation by 95% while preserving the original record format.

| Standalone core | Time, ms | Allocated, MB | Allocation change |
| --- | ---: | ---: | ---: |
| Resume 100 rounds | 6.67 → 6.32 | 1.54 → 0.82 | −47.0% |
| Resume 1,000 rounds | 16.84 → 11.55 | 14.95 → 7.71 | −48.4% |
| Resume 90 runs | 131.38 → 71.52 | 148.59 → 105.46 | −29.0% |
| Publish 1,000 rounds | 23.53 → 16.55 | 46.27 → 2.25 | −95.1% |
| WebSocket frame, 500 turns | 3.29 → 3.34 | 0.29 → 0.29 | 0% |

One [initial comparison](trial/original-core.csv) showed the 500-turn frame benchmark taking 11.6% longer. The repeated groups above gave a 1.3% difference with overlapping ranges and unchanged allocations. Keep frame decoding separate from trying to send an entire conversation.

The [transport comparison](trial/provider.csv) uses loopback. The server drains each request. A cold encoding cache still uses an open connection. Appends extend the conversation one item at a time. HTTP sends full input again. A WebSocket can send just the new items when the preceding response matches.

| 1,000-turn transport | Time, ms | Allocated, MB | Allocation change |
| --- | ---: | ---: | ---: |
| HTTP, cache cold | 20.72 → 19.70 | 31.86 → 17.01 | −46.6% |
| HTTP, append | 11.04 → 10.33 | 15.23 → 0.38 | −97.5% |
| WebSocket, append | 12.91 → 4.78 | 49.89 → 0.34 | −99.3% |
| Rejected upgrade then HTTP | 17.94 → 10.39 | 50.01 → 0.43 | −99.1% |

Most of the savings come from reusing already encoded input without building another large copy. These numbers measure request construction and transport overhead. The product still waits for the user to submit before sending the first request.

### Host-side request preparation

| UAH 4 MiB body | Time, ms | Allocated, MB | Allocation change |
| --- | ---: | ---: | ---: |
| Compressed model request | 3.87 → 4.49 | 14.03 → 2.17 | −84.5% |
| Compaction trigger | 7.08 → 1.95 | 14.36 → 4.20 | −70.7% |
| Guardian markers | 7.90 → 7.41 | 22.04 → 16.75 | −24.0% |

The [body measurements](trial/body.csv) use the same test payload for each revision. An initial run read two different versions of `transport.go` to generate the payload. We discarded it and repeated the eight groups with both binaries reading the older file.

Streaming compression saves about 11.9 MB in this warm 4 MiB case. It adds 0.62 ms and 317 bytes on the wire (1,423,122 → 1,423,439). At 64 KiB the change took 61.0 → 57.6 µs with identical compressed length. The guardian timing and allocation ranges overlap. The trigger change kept the same wire length. A cold encoder costs more than a reused one. An earlier unbounded streaming prototype allocated about 20.7 MB on first use and was discarded.

### Large idle input

A 32 MiB input could stay alive through the WebSocket continuation after clearing the adapter's input cache. Across [20 observations per build](trial/socket.csv), the median post-GC increase after that clear was 33,592,208 → 29,232 bytes. All three follow-ups in every observation still used the prior response. Median append time was 41.3 → 39.2 ms. The 1 MiB case kept its normal cached prefix.

We discarded a two-pass digest that made the large append slower. The [accepted change](README.md#revisions-and-checks) checks an oversized prefix in one pass. This bounds the transport's reference to input. It does not bound every request field, output or application cache.

## First visible answer

[Cold and warm traces](trial/resume.csv) span submit to the first terminal write containing streamed answer text. Each cell reports p50 / p95 in milliseconds from 30 pairs per build. The real TUI renders at 30 Hz. The local responder waits 50 ms before the first delta and holds completion until that delta appears on screen.

| Local endpoint or history | Cold start | Cold candidate | Warm start | Warm candidate |
| --- | ---: | ---: | ---: | ---: |
| WebSocket | 102.6 / 103.9 | 103.3 / 105.3 | 103.1 / 139.4 | 103.0 / 117.0 |
| WebSocket with 150 ms delay | 265.2 / 268.7 | 263.8 / 267.2 | 114.4 / 118.8 | 113.3 / 116.0 |
| HTTP | 103.9 / 105.1 | 103.7 / 104.6 | 104.2 / 138.9 | 102.8 / 137.7 |
| Upgrade rejected, HTTP used | 103.1 / 104.4 | 103.8 / 105.3 | 136.6 / 139.3 | 103.1 / 139.2 |
| Compacted with checkpoint | 114.8 / 116.0 | 114.4 / 117.1 | 138.1 / 139.3 | 137.6 / 139.1 |
| Compacted without checkpoint | 299.3 / 306.6 | 242.7 / 257.3 | 309.0 / 323.3 | 245.8 / 271.6 |

All 360 pairs opened offline, generated once per submit and reused the connection on the follow-up. The 720 generations include no speculative requests. Missing-checkpoint restore dropped from 152 to 108 ms on the first submit. The cold answer arrived about 57 ms sooner on screen. There is little change with a valid checkpoint.

The one-frame swings on short warm turns are inconclusive. The [earlier study](../P10-resume-latency/research.md) guided a separate 100-pair socket repeat per build during development. A warm tail difference did not persist. Only the artificially delayed handshake was consistently expensive compared with normal connection setup. Keep existing session reuse. Neither login nor a cold OS file cache was timed.

## History

Keep the borrowed line reader and evict decoded pages outside the working window. The [mapping study](../P9-mapped-history/research.md) found similar allocation with a reusable reader and a mapping. A live log can be shortened. The reader needs no mapped window to invalidate.

The [UI traversal](trial/history.csv) used the same files in paired processes. The ordered search keys, sampled terminal frames and return to the original tail matched. Median values below cover five processes per build and size.

| Metric | 197 runs, start → candidate | 1,962 runs, start → candidate |
| --- | ---: | ---: |
| Maximum items in memory | 4,122 → 2,691 | 41,187 → 2,746 |
| Heap retained at tail, MB | 4.96 → 2.49 | 39.55 → 3.30 |
| Process peak RSS, MB | 50.58 → 48.79 | 142.10 → 50.84 |
| Cumulative allocation, MB | 74.11 → 65.18 | 678.54 → 525.66 |
| Minor faults | 1,405 → 1,298 | 6,969 → 1,377 |
| Open to first view, ms | 14.93 → 14.38 | 14.43 → 13.64 |
| Search, ms | 113.6 → 109.9 | 843.3 → 813.6 |
| Redraw p50 / p95, µs | 118 / 196 → 96 / 131 | 113 / 171 → 94 / 138 |
| Distant jump p50 / p95, ms | 0.19 / 0.22 → 12.92 / 15.23 | 0.20 / 0.23 → 12.71 / 13.42 |

A search followed by 62 jumps across the large transcript took 756 ms for the jumps alone, up from 13 ms when every result was resident. Each jump can require another read. The median of the process maxima was 15.1 ms. The candidate kept 55 additional markers for the larger session. Search metadata, selections, live activity and whole runs still take space. In a separate reader test, a single 4,908-record run including an image reference and a final 2 MiB unterminated UTF-8 input retained about 5.7 MB. There is no constant byte bound for one enormous run.

## Conversation features

### Background compaction

Keep `UAH_BACKGROUND_COMPACTION=on` opt-in. The normal compaction threshold and cheaper elision still apply. The model, tools, effort and exact prefix must match before a prepared summary replaces anything. A stale result cannot replace the current input. The [synthetic trial](trial/compaction.csv) took five measurements per cell.

| Script | Wait after the tool, off → on | Requests, off → on | Peak heap, MB, off → on |
| --- | ---: | ---: | ---: |
| Summary ready | 140.0 → 20.7 ms | 4 → 4 | 5.91 → 6.11 |
| Summary still running | 280.7 → 128.4 ms | 4 → 4 | 5.86 → 5.99 |
| Stop before compaction | No wait | 2 → 3 | 5.50 → 5.53 |

Both useful cases adopted one summary and kept the tail. The post-compaction estimate was 6,517 → 6,529 tokens. The wait spans the second tool finishing to the next foreground request arriving. Stopping early discarded one prepared response. The extra synthetic call reported 220,000 input and ten output tokens. These scripted counts illustrate the cost of speculation. They are not a price or usage forecast.

### Side conversations

`/btw` holds a fixed 12 KiB excerpt and at most six complete exchanges within 32 KiB. Questions stop at 4 KiB, replies at 8 KiB. The request has a 90-second deadline and a 2 MiB response limit including reasoning. Esc or Ctrl+C closes the panel. There is no side session to resume or fork. The provider receives the excerpt, follow-ups and question. Its retention policy applies.

The [UI probe](trial/side.csv) compared the product immediately before the side changes to the paired candidate. A 256 KiB pasted question is rejected before layout. The paste probe's allocation fell from 17.39 MB to 11 KB. The 3,500-line undo probe retained 7.82 → 0.95 MB. Thirty-two open/close cycles left a median 664-byte heap increase after collection. A full-budget ASCII request took 50,197 bytes including framing. Escaping can increase this.

Peak and cumulative memory still matter. The 16,000-delta stress case allocated 10.47 MB in total and the rejected oversized response allocated 11.29 MB. The side marker was absent from saved state, exports, prompt history, steering, the next main request, compaction, fork and resume in the fixtures. This is application-level isolation. It does not erase provider data or promise zero memory use.

### Headless scripts

A completed `exec --goal` writes the final answer once. The scripted continuation verified stdout against `-o`. Interrupted or incomplete goals have no success answer. Interrupting before stdin closes returns 130. A closed stdout returns 1 and preserves the completed file result. The ordinary leading `-`, line-oriented `--stdin`, review continuation and JSON event paths keep separate tests.

## What changed in core

- **Session records.** Read tagged payloads in place. Use a shared streaming encoder for append and fork. Publish the staged child only after writing and syncing it. A regression test switched writers mid-log and lost the second writer's record on the next append. Resume now invalidates stale positions. This still assumes a single writer at a time.
- **Shell results.** Read the exit status without materializing stdout and stderr. Reuse an already decoded result for display. A saved command with an uncertain dispatch becomes an explicit unknown outcome. Late updates cannot replace a terminal result.
- **Provider requests.** Share the five built-in providers' defaults and capability flags. Both hosts keep their own constructors. The product still decides login, model limits, advisor availability and compaction policy. Reuse encoded input in a replayable request body for HTTP, fallback and WebSocket. Use a length-prefixed digest when a large WebSocket prefix would otherwise stay resident. Response fields and total process memory fall outside the cached-input bound.
- **UAH adoption.** UAH writes each record through a 64 KiB staging buffer. It reads shared provider facts and shell recovery outcomes, compresses a replayable input stream and avoids a second full copy when adding a compaction trigger. The runner protocol and uagent v0.10.0 stayed unchanged.

No provider plugin host was introduced. A future MCP task can build on explicit operation identity and stable terminal results. Negotiation, acceptance handles, polling, visibility and permission choices still need work in [189](../189-mcp-upgrade/README.md).

## Correctness and review

**A real command ran twice on the old runner.** The [cross-runner test](../../../internal/engine/embedded/recovery_parity_test.go) leaves a file append in place and truncates its synthetic log before the acknowledgement. On the released process runner the counter gained a second line. With this pair, either runner can reopen first, the counter stays at one and both see the same unknown outcome after two restarts. This is safe recovery from ambiguity. It cannot prove exactly-once execution for an external tool.

| Boundary | Evidence |
| --- | --- |
| Durable state | Old records, encoder parity, malformed and partial tails, interrupted staging, checkpoint and full replay, writer switches, late operations, fork continuity and one parent effect |
| Provider requests | Real loopback clients with explicit endpoints, unknown models, tools, priority rejection, Codex output limits, retry, cancellation, full and incremental WebSocket input, fallback and a closed session |
| History | Borrowed records across buffer boundaries, oversized UTF-8 input, cancellation, eviction, selection, grouped tools, pinned prompt, resize, searches and return to the same tail |
| Scripts | Real pipes for exec and review, leading `-`, `--stdin`, interruption before EOF, closed stdout, JSON events, `-o`, tools, subagents, goal completion and budget limits |
| Local trial | Interactive long and short runs in isolated terminals. The word reached the side panel and a follow-up. It was absent from the next main request. The noninteractive checks also verified a resumed tail after compaction and matching goal output |

The independent pass found three failures. One focused recheck caught a fourth. Each was reproduced before correction. No further broad reviews were run.

| Item | Failure and fix | Join |
| --- | --- | --- |
| 186 | A 400 or 415 on a compressed background summary caused a plaintext retry and changed the foreground preference. Preparation now returns that rejection after one attempt | `604c60e9` |
| 187 | A Unicode separator after `/btw` could route a side question into main history or steering. Use the same whitespace boundary in command parsing and draft handling | `afc196a0` |
| 188 | An output pipe error could clear an already completed answer. A completed `-o` file now survives. Incomplete goals still have no success answer | `eb5646b3` |
| 187 | Paste cleanup dropped form feed, vertical tab and U+0085, joining the command and its text. Preserve a separator. Seven cases now exercise paste through Enter and check main history | `54292892` |

## Verification and limits

- Standalone core `1eafc93` passed `make test check build`, including the race suite, vet, formatting checks and the runner build. The retry fixture now consumes the test request before simulating EOF, removing an accidental connection reset.
- At UAH `2bb6edb3`, focused product checks ran on both released dependencies and the local core before adoption. The [provider parity tests](../../../internal/engine/embedded/clients_test.go) compare embedded clients with the library clients. The process runner is built from the same selected core.
- No live provider, personal transcript, account data, desktop automation, public CI, release tag or package update was used. Synthetic latency and token fixtures cannot establish live savings or summary quality. The owner's other branches and checkouts were preserved.

## Current main and checks

After PR #18 landed, we merged the Computer Use idle reset fix into the integration tree. The preview uses UAH `1eafff50` with the same core and uagent. The [updated main](trial/owner.json) and [integrated build](trial/joined.json) each ran the 22 scenarios three times on the recorded input. The comparator raised no alerts. Large resume took 264.8 → 190.4 ms and allocated 309.2 → 207.6 MiB. Whole-fork allocation went from 1,307.4 to 831.6 MiB. Both recorded four idle wakeups per second, zero idle terminal bytes and zero leftover connections or goroutines in the leak test. This pair checks the updated code. Use the eight groups above for the performance estimate.

The clean preview revision passed the readonly build, the complete UAH race suite (57 packages with tests) and golangci-lint v2.15.0 on macOS and with `GOOS=linux`. Go built the test binaries in the local workspace. For the sandbox test only, the test process disabled that workspace so its own temporary modules could build. The separate runner, headless demo and two isolated interactive terminals all passed. Documentation and its review records follow the tested code.

For the final checks use the [release record](release-checks.md#application-release).
