# Measuring many UAH instances

[Findings](README.md) · [Prior allocation trial](../P12-allocations/README.md)

## Compared builds

The trials used a 14-core Mac with 36 GiB of physical memory, Darwin 27.4.0, Go 1.27.5 and local model servers. Power checks showed the Mac plugged in during the combined comparison. One group ran at a time. The machine was available for normal use. Small differences in elapsed time can come from process scheduling, the loopback server and the collector.

| Input | A, previous trial | B, selected trial |
| --- | --- | --- |
| UAH CLI | `76f554c8` from P12 | `1eafcd6c` from P16 |
| UAH test harness | `1eaf9f81` | `1eafcd6c` |
| uah-core | `1eafdc1` | `1eafdc1` |
| uagent | v0.10.0 | `1eaf01a` with the decoder from `1eaff9c` |

A's harness adds the same test server and request checks as B. The CLI came from the previous trial unchanged. The two standalone runner binaries have the same SHA-256 digest. The local Go workspace supplies both libraries to B. The source module pins still refer to published versions.

The local evidence bundle lives at `/tmp/uah-1.24-scale/evidence`. Run `python3 -B verify.py` there to check the raw samples and reproduce the tables in memory. The [in-tree process test](../../../tools/perf/README.md#compare-concurrent-processes) can compare other compatible builds. The bundle includes the additional probes and their commands.

## Shared inputs

One synthetic tool recording supplied three histories. New recordings contain different paths, IDs and timestamps, so byte counts can vary between recordings. Each worker got a private copy, its own state and its own workspace. The next group started from a clean copy with the same path names because paths are part of the model input.

| Fixture | Records | JSONL bytes |
| --- | ---: | ---: |
| Small | 108 | 372,114 |
| Medium | 1,995 | 7,192,657 |
| Large | 10,002 | 36,108,932 |

The default comparison ran groups in `BAABABBA` order, four samples per build. The heaviest cases ran `ABBA`, two per build. Tables give the median of each build's groups. A worker is one separate process. Workers within a group share the scheduler, so they do not count as independent repetitions. The CSV tables report time and CPU in milliseconds unless marked otherwise. One MiB is 1,048,576 bytes.

## What each component test isolates

The three separate studies each compare an isolated change to P12. Their percentages cannot be added to the whole-process measurements.

- [P13 scanner](trial/scanner.csv) uses the dedicated uagent operation scan. Each build has five samples per size. B uses the one-pass decoder with a cleared record value. This benchmark measured the prototype that cleared the value just before filtering. The final change moves that reset after filtering. The combined CLI runs use the final code. A 16,000-case comparison checked the recovered operation state against the original decoder.
- [P14 retention](trial/retention.csv) includes a 3 MiB prompt and a 1 MiB reply with and without a saved answer, plus six 512 KiB prompts. Only instrumented samples report live Go heap after the existing drain. The plain process rows measure footprint and CPU without that instrumentation. Each group uses a fresh process. All eight groups for each case agree on request bytes and answer hashes.
- [P15 streaming](trial/streaming.csv) measures a blocked and an ordinary consumer, a reducer without painting, whole frames, Markdown alone and warmed transcript positions. Each benchmark has four samples per build. The frame checks replay identical update boundaries, independent of scheduler batching. All 940 streamed frames, 890 window draws and 110 command dispatches matched. A separate 4,320-draw Markdown corpus had 4,304 successful baseline draws. They matched exactly. The other 16 draws represent four inputs that panicked on the original renderer and now render successfully.

## Worker costs

[Workers](trial/workers.csv) uses the actual `uah exec --stdin -q -s` CLI and a scripted HTTP reply. The harness waited one second after launching the last process, then issued each prompt to every worker. It checked the number of requests, the sorted body hashes and byte counts per turn, every printed answer, clean EOF and the exit status. The sorted hashes check the group as a whole. The separate transport test also checks the worker identities.

- CPU adds child user and system time from startup through exit. It excludes the external test driver. Timing starts when the parent begins writing each batch of prompts. It ends for each worker when the parent receives its full printed line.
- Worker p50, p95 and the last reply describe the same batch. For subsequent turns the harness takes the median across those turns within each group before comparing groups. The last worker can move in the opposite direction from the median worker.
- Peak is the largest sampled sum of live process footprints during the prompts. The sampler reads macOS physical footprint with up to 10 ms between polls, so it can miss brief peaks. Startup and the intervals between prompts have separate readings. The sum is an estimate of the charge to the workers. It does not measure total system memory.
- [Pauses](trial/pauses.csv) give the group footprint two seconds after the last reply and, in longer cases, again after five more seconds. Idle CPU and wakeups cover the final half second of the first pause. No forced garbage collection runs in the CLI trials. [Memory pressure](trial/pressure.csv) uses system-wide counters. A changing number of compressed pages cannot be attributed to UAH alone.
- `gomax=2` limits Go scheduling per process. Zero leaves the scheduler at its normal setting. The pasted-input cases add 524,288 ASCII bytes per prompt and raise only the fixture's context limit so all six prompts reach the loopback server. Nonblocking writes prevent a large paste to one worker from delaying every other worker.

## Terminal and transports

[Terminal](trial/terminal.csv) runs 16 independent processes using the real TUI and a terminal in memory. All transcripts must open before the group can start typing. Each worker received the same scripted deltas, reached the idle footer and then closed. The test read the saved run and checked the full answer and exactly one assistant event. The request hashes match in worker order. Bursts have 4,097 chunks, paced answers 401, code 259 and short replies 33. A final marker counts as one chunk.

CPU, allocated bytes, allocation counts and render time are sums from typing to idle. They include the in-process model stub and terminal. The last reply is timed by the parent. View p95 is the median of the workers' own p95s. A busy UI may batch more updates, so the component study separately checks the same frames one by one. Allocated bytes include objects Go later frees. They can fall even when peak memory changes little.

[Transports](trial/transports.csv) uses the same CLI for two prompts with plain OpenAI HTTP, forced Codex HTTP and Codex WebSocket. The Go test checks each worker's request bodies across groups with SHA-256 before reporting the group. HTTP hashes cover the transmitted body before decompression. WebSocket hashes cover the complete message. The raw logs carry lengths and the pass result. An intentional equal-length prompt substitution failed this check. Byte counts describe model messages handled by the test server, excluding network framing.

## Resume and interruptions

[Resume](trial/resume.csv) measures a fresh engine with a warm local index and a second submit in the same engine. The UI runs at 30 Hz. A scripted 50 ms delay precedes streamed text. Completion waits until that text appears. The socket, delayed, HTTP and fallback cases use the short history. The delayed case adds 150 ms to connection setup. The checkpoint and replay cases use a compacted long history with the checkpoint present or removed. Each build has ten observations per case in two groups of five, in `BAAB` order. Open time is reported separately from submit to first paint. The probe checks model sends and connection counts. It records request sizes for timing context. Exact body comparisons use the separate process, terminal and transport fixtures.

[Interruption tests](trial/interruptions.csv) hold an in-flight reply. A competing writer must lose the session lock before reaching the model. The driver sends SIGINT, SIGTERM or SIGKILL to its own workers, opens the interrupted session with the opposite build and reopens it with the original build. Each step checks the expected user inputs in order. Separate mixed-engine checks use a completed and a torn record and the first durable copy of a result. Both tool outputs must survive two reopens with exactly one side effect each.
