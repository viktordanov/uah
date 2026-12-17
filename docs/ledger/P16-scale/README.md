# P13–P16 · Concurrent workers

[Ledger](../LEDGER.md#p16--concurrent-workers) · [Method and samples](method.md) · [P12 comparison build](../P12-allocations/README.md)

**Keep the Go changes and stop here.** The largest savings came from reusing rendered text during streaming and releasing input between large prompts. Ordinary headless workers used about 2–3% less CPU in the four-turn groups. Some groups finished later or peaked higher. These results do not justify a rewrite or a claim that every response is faster.

1. [Try it](#try-it)
2. [What changes at scale](#what-changes-at-scale)
3. [What changed in the code](#what-changed-in-the-code)
4. [What the trial ruled out](#what-the-trial-ruled-out)
5. [Recovery and release](#recovery-and-release)

## Try it

On the test Mac, use the local demo. The first command streams a scripted answer with a code block. The second runs the offline checks without a terminal. The helper uses disposable directories. Run `/tmp/uah-1.24-scale/demo` without arguments to browse a 10,002-record session and try `/btw` with a follow-up. Press Esc to return to the main conversation. Use `/quit` to leave.

```sh
/tmp/uah-1.24-scale/demo stream
/tmp/uah-1.24-scale/demo check
```

The previous trials remain available. The [runtime view](../RUNTIME-VIEW.md) shows the branches and local workspace. The trial does not install or publish anything.

## What changes at scale

A is the P12 trial. B is P16 with the selected P13–P15 changes. Each arrow compares group medians on the same machine and generated histories. CPU is the total processor time across the workers. Peak and idle are sampled group footprints. The [measurement notes](method.md) give the sample counts and limits.

### Headless sessions

| Workers × records | Total CPU seconds | Turn one p50, ms | Last worker on turn one, ms | Peak MiB | Idle MiB |
| --- | ---: | ---: | ---: | ---: | ---: |
| 16 × 10,002 | 15.93 → 15.40 | 420 → 418 | 426 → 425 | 1,784 → 1,818 | 464 → 445 |
| 32 × 1,995 | 11.71 → 11.44 | 286 → 264 | 290 → 311 | 1,235 → 1,244 | 724 → 719 |
| 64 × 108 | 14.21 → 13.93 | 533 → 516 | 571 → 595 | 1,357 → 1,360 | 1,238 → 1,243 |

The first-turn p50 improved while the last worker took longer in the 32- and 64-worker groups. At 64 workers the idle difference was under 0.1 MiB per process. [Detailed measurements](trial/workers.csv) include two-turn stress runs, longer conversations and the default scheduler.

### Longer conversations and denser groups

| Workers × records | Turns | CPU seconds | Peak MiB | Idle MiB |
| --- | ---: | ---: | ---: | ---: |
| 16 × 10,002 | 8 | 28.67 → 27.72 | 2,071 → 2,049 | 415 → 429 |
| 32 × 1,995 | 8 | 20.93 → 20.58 | 1,434 → 1,458 | 841 → 833 |
| 64 × 108 | 16 | 44.71 → 46.00 | 1,572 → 1,580 | 1,449 → 1,439 |
| 32 × 10,002 | 2 | 18.35 → 17.74 | 3,402 → 3,370 | 829 → 816 |
| 64 × 1,995 | 2 | 13.96 → 13.96 | 2,466 → 2,488 | 1,586 → 1,577 |
| 64 × 10,002 | 2 | 38.75 → 38.07 | 6,976 → 6,860 | 1,833 → 1,715 |

With Go’s default scheduler the 32-worker, eight-turn group used 1.7% less CPU. The 64-worker, 16-turn group used 2.9% more CPU, and the last worker took 19 ms longer on later turns. These cases used different inputs and turn counts. They do not measure the effect of the scheduler itself.

With the largest histories, 64 workers used 116 MiB less at peak. The final worker finished the second turn 53 ms later. With only two samples per build, idle footprints also varied by more than the difference between medians. The [system counters](trial/pressure.csv) recorded no swap-outs during any of the 68 headless groups.

### Large pasted prompts

With six 512 KiB pastes each, 16 workers used 404 → 335 MiB after the last reply. With 64 workers the peak fell from 2,911 to 2,692 MiB and idle from 1,606 to 1,540 MiB. The [five-second follow-up](trial/pauses.csv) showed the same savings. The 64-worker case has two groups per build. The separate one-worker trial saved 31% at idle. Multiplying its saving by the worker count would overstate the result.

### Sixteen active terminals

| Reply | Allocated MiB | CPU ms | Peak MiB | Last finish, ms |
| --- | ---: | ---: | ---: | ---: |
| 4,097 chunks in a burst | 646 → 296 | 1,660 → 1,529 | 429 → 390 | 302 → 338 |
| 259 chunks of code | 254 → 206 | 1,872 → 1,653 | 367 → 361 | 1,017 → 1,007 |
| 401 paced chunks | 168 → 124 | 2,211 → 2,038 | 350 → 329 | 1,074 → 1,075 |
| 33 short chunks | 94 → 90 | 500 → 524 | 309 → 310 | 148 → 161 |

All 512 [terminal runs](trial/terminal.csv) saved the expected answer and exactly one assistant event. The burst used 54% fewer allocated bytes and the last worker finished 35 ms later. The code stream used 12% less CPU. The short reply used 5% more CPU. The savings were largest during sustained text updates.

### Connections and resume

All 896 [transport requests](trial/transports.csv) matched. The test confirmed the same WebSocket carried both turns and that Codex HTTP used zstd. CPU fell between 1% and 6% across the five cases. Idle memory rose by 11 MiB for four long histories on Codex HTTP. On the equivalent WebSocket test it rose by 5 MiB. No transport change was selected.

The [resume test](trial/resume.csv) measures time from submit to first visible text. Both columns include the scripted 50 ms delay. Opening the indexed session is separate.

| Resume case | Cold to text, ms | Warm to text, ms |
| --- | ---: | ---: |
| Socket | 101 → 101 | 101 → 102 |
| Delayed connection | 260 → 259 | 118 → 117 |
| Forced HTTP | 103 → 102 | 102 → 102 |
| Fallback to HTTP | 102 → 102 | 102 → 102 |
| With checkpoint | 111 → 111 | 136 → 136 |
| Forced replay | 218 → 210 | 225 → 238 |

The indexed session opened in about 35 ms with either build. All 120 warm follow-ups reused their connections. The delayed case shows the value of that reuse in both builds. With a checkpoint, time to first text was nearly unchanged. Forced replay reached text 7 ms sooner on the first submit and 13 ms later on the follow-up. Both differences fit within one frame at 30 Hz.

## What changed in the code

- **P13, uagent.** Operation recovery decodes a candidate record once, clears the destination before reuse and discards malformed records. It preserves legacy field matching. The [36 MB scan](trial/scanner.csv) took 20.35 → 14.02 ms and 11,404 → 1,401 allocations. The scanner is only one part of opening or continuing a conversation.
- **P14, UAH.** A parent passes settings to children without keeping the turn’s prompt and messages. The stdin loop keeps a final answer only when a goal or output file needs it. The in-memory approval transcript keeps what its renderer can use. The tool action, original events and saved conversation stay intact. The [retention checks](trial/retention.csv) distinguish live heap from process footprint.
- **P15, UAH.** Adjacent model deltas and streamed transcript items grow their own text buffers. The TUI reuses unchanged Markdown rows, draws the banner on demand and shares positions between painting and selection. The [544-frame comparison](trial/streaming.csv) took 40.25 → 31.64 ms and allocated 19.56 → 10.76 MiB. A warm frame in the middle of a 200-run history took 38 → 19 µs in isolation. An indented blank line at the end of a code fence can no longer trigger a slice panic.
- **P16, UAH.** The process test checks model request hashes per worker and turn across three transports. Testing with an aliased temporary directory also caught repeated context. The same workspace could be opened through two names, changing the text of an include label. UAH now uses the startup heading for that label. A real rule edit still appears once.

## What the trial ruled out

Sharing one scan across all three modules cut CPU by 1.7% in the prototype, but delayed the first response by 7% and required new public interfaces. Reusing an operation fingerprint helped later prompts at the cost of a new cache validation path. Retiring completed output earlier reduced peak memory by 2.6% and increased total response time by 7.4%. UAH keeps the simpler decoder and the P12 core recovery logic.

The alternative request encoder reduced allocation volume while raising idle footprint in the recorded runs. A streaming WebSocket writer split one compressed frame into 1,429 fragments and sent more bytes. Its lower local allocation volume did not justify the transport change. Extra forced collections, a response-ID change and a wider command dispatcher change also failed their controls.

The profiles pointed to repeated parsing, copying, rendering and objects kept alive between turns. No isolated computation looked expensive enough to justify passing data across a Rust boundary. The original Go module boundaries, scheduler defaults and connection behavior remain in place.

## Recovery and release

The [interruption tests](trial/interruptions.csv) covered 224 sessions in both directions. All 224 competing writers were blocked. After SIGINT, SIGTERM or SIGKILL, all 448 reopens succeeded. The model received the expected input sequence on all 896 requests. The 18 standalone and embedded recovery cases preserved two outputs through each interruption, with no repeated side effects. P12 and P16 have the same runner, so these checks cover two distinct standalone builds.

The combined CLI and offline demo passed local checks, including the full race suites, vet, rendering and memory limits. The two repositories with lint gates passed the pinned macOS and Linux lint configurations. No live model or external review was used in this round.

**Open.** The owner decides whether to include the combined build in v1.24. The local previews and current release pins remain available until then.

1. Review the [branch map](../RUNTIME-VIEW.md) and try the paired build. P12 can still be evaluated separately. P16 includes P14 and P15. P13 is the uagent branch used alongside it.
2. After explicit approval, compare the current main branches and release heads with the tested revisions. Reconcile any owner changes on integration branches and rerun the affected checks. The core and product branches here already include their prior P11 and P12 histories.
3. Follow the [library release procedure](../../releasing.md) for the approved uagent and uah-core commits. Both need published versions before UAH can consume the complete trial outside a workspace. Verify each tag and artifact.
4. Pin both exact versions in UAH with `GOWORK=off`. Review the module diff and repeat build, race, lint, documentation, standalone runner and embedded recovery checks. Follow the [v1.24 handoff](../192-runtime-integration/handoff.md) with both library pins, then the [package runbook](../../releasing-packages.md) after the owner authorizes publishing.

The local branches leave the released module versions unchanged. No release tags or package changes are part of this trial.
