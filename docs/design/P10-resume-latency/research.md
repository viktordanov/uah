# P10 · Connections and resume latency — research

Researched at `1eafec5ec559120f715052573ea12bb20c3eae14` on 2026-12-16.

The [paired measurements](../192-runtime-integration/results.md#first-visible-answer) came later. The overlap experiment below is a proposal.

## Summary

uah reuses live connections, but a closed session loses its WebSocket and continuation. Measure the first visible answer after reopening, then try overlapping a single handshake with request preparation before considering any speculative upload. No timing or cost benefit has been established.

## Current state

### What opens and what waits

- The TUI resolves the session, opens it and reads a recent page on resume (`cmd/uah/tui.go:123–155`, `internal/app/setup.go:63–67`). The page size is 32 runs, with older pages requested separately (`internal/tui/bubble/pages.go:13,104`). An unavailable index or saved rewind can force full replay (`internal/store/query.go:214–238`, `internal/session/pages.go:116–150`). SessionOpened precedes startup hooks (`internal/session/session.go:293–323`), so that event alone cannot measure readiness.
- The model needs its own context. Under the session lock, the runner can restore a projected checkpoint and tail or replay on a miss (`internal/engine/embedded/resume.go:107–154`, `resume_request.go:90–109` in that directory). The parity test compares actual requests after compaction and invalidation (`resume_test.go:15–70`). A hit can save local work while leaving the first full network input unchanged. The UI page is never a substitute for that input.
- Existing `load` measures open and submit to fake arrival. The separate `tui` scenario measures frame and paint. Both use the ordinary openai provider (`tools/perf/perf/env.go:28–32,98–110`, `scenarios.go:83–106,112–150,169–229`, `tools/perf/README.md:50–51`). Neither establishes time to a rendered answer over the Codex WebSocket.

### What survives a run

Paths here are under `internal/engine/embedded/` unless qualified.

- HTTP transports live on the engine, grouped by response header timeout, with HTTP/2 enabled and 90 seconds of idle retention (`transport.go:53–78`). The Codex provider uses a fresh routing pointer per wiring and a session and base URL socket when enabled (`client.go:45–55`, `clients.go:63–86,170–198`). Only turn requests go over it. Summaries and reviews use HTTP. Forget and engine close dispose of sockets (`socket.go:20–68`, `engine.go:213–224,287–299`).
- At the `go.mod:28` pin, uah-core v0.12.0, `harness/llm/responsesapi/websocket.go:108–115,157–206,280–318,398–420` adds a URL and handshake header check including authorization, excludes turn state, expires idle sockets after ten minutes and can route concurrent use to HTTP. The outer map alone does not establish a cross-login leak. The transport parses the full body and checks the prefix before sending a delta (`:614–655,676–756`). Smaller frames do not prove cheaper local preparation or fewer billed tokens.
- Missing previous response or connection limit can trigger one resend (`:206–263`). Upgrade rejection 426 sends the request over HTTP. Three counted failures switch subsequent requests to HTTP for that transport. A canceled handshake or handshake 401 does not count (`:189–201,336–364,937–959`). Fallback is checked before handshake matching, so explicitly test whether a login change inherits degraded transport.
- `transport.go:80–94` traces HTTP phases after rewriting. `socket.go:71–95` sums WebSocket writes but overwrites the send reason. An upgrade byte, a metadata event and the first visible answer are different milestones.

### Codex comparison

Paths are under `codex-rs/` at main `3cf6869a2481f1e9cad04a09dfeea3861f29df11`.

- `core/src/session/session.rs:2374–2389` schedules startup prewarm after initial MCP setup. `core/src/session/startup_prewarm.rs:138–180,425–499,510–578` overlaps connection and preparation, bounds the consumer wait by remaining timeout and can skip an unclaimed empty-input warmup when a turn arrives. `core/src/client.rs:17–26,1964–2029,2031–2046,2976–2991` separates preconnect from a non-generating create that waits for completion and may seed a compatible continuation.
- Restored history prewarm defaults off (`features/src/lib.rs:1576–1581`). In this checkout the restoring receiver resets its mode to Base and the caller discards the returned snapshot (`core/src/session/startup_prewarm.rs:59–70,499–533`). The explicit History API (`core/src/codex_thread.rs:434–445`) clones history. Do not assume every resume uploads history early. The startup prewarm module is unchanged from `rust-v0.178.0`.
- Both versions distinguish session fallback on upgrade rejection from timed recovery with a five-minute cooldown (`core/src/client.rs:194,2223,3119–3171`, tag lines 191, 2184, 3071–3121). Main also groups HTTP reuse and routing by turn and auth owner, checking settings, route and prior completion (`core/src/client/http_transport.rs:1–31,53–93`, `core/src/client.rs:2173–2178,2302–2309`). This HTTP cache is a change since the tag.

## What must be done

1. **Establish the baseline.** Extend `tools/perf/perf/env.go` and `scenarios.go` with a synthetic Codex login and a combined resume and answer scenario. Extend `testing/fakellm/socket.go:25–77` and `fakellm.go:257–279,289–317` to count accepted connections, upgrades without requests, full and incremental frames, resends and completed answers. Keep existing load and TUI series comparable.
2. **Attribute the delay.** Instrument `cmd/uah/tui.go`, `internal/engine/embedded/resume.go`, `modelcall.go`, `transport.go`, `socket.go` and the perf renderer in `tools/perf/perf/tui.go`. Use monotonic timestamps and anonymous trial IDs. Record the three intervals below and keep overlapping spans separate. Never log headers, bodies, handshake keys or login identifiers.
3. **If connection setup dominates, test handshake only.** In uah-core `harness/llm/responsesapi/websocket.go`, expose cancellable single-flight preconnect using the real handshake builder. In embedded `client.go`, `clients.go`, `socket.go` and `engine.go`, start after explicit submit once the login and endpoint are known, overlapping remaining preparation where possible. Measure actual available overlap. Let the real turn claim the same attempt within its original deadline and retry budget. Cancel on close or owner change, discard stale completions and never persist a response ID. Send zero speculative creates and exactly one full input on a successful cold turn. Release core and update `go.mod` and `go.sum` if retained.
4. **If local preparation dominates, profile first.** Split replay, projection, encoding and full-body reparse in `resume_request.go` and core `responsesapi/request.go` and `websocket.go`. Try reusing immutable encoded items for the same request only if parsing is material. Preserve full replay parity and keep per-projection markers local (`resume_request.go:125–140`). If first-event wait dominates after arrival, report the residual separately. A fake cannot demonstrate provider cache savings.
5. **If transient fallback persists, test bounded recovery independently.** In core `websocket.go` retain session-long 426 suppression. After three transient failures try one fresh upgrade on the next eligible turn after five minutes. Use a generation check so late failures cannot extend cooldown. No timer-driven connections or replay of partial output.

## Decisions for the owner

- Start after submit. An earlier handshake on explicit resume could hide more delay but contacts the provider when someone only wants to read. Keep that experiment opt-in and separate. Defer non-generating creates until handshake-only data justifies their extra round trip and bytes.
- Bind authenticated warm state, fallback and turn routing to an opaque login generation plus session and effective endpoint. Recheck on claim and before sending. Drop old state on logout, refresh or switch. Keep HTTP authorization per request and isolate any owner-specific pool configuration. Coordinate with item 190.
- Repeat quarterly and after changes to transport, login, startup or checkpoint handling. Save comparable results and revisions alongside the study. These are proposed gates and cadence.

## Verification

| Interval | Record per trial |
| --- | --- |
| Open | Process start or in-app selection to interactive transcript paint, split setup, session open and recent page. Track index state, page count, CPU and peak memory. |
| Prepare and send | Submit to body ready, write complete and first generating request arrival. Count checkpoint hits and misses, bytes read, dials, HTTP GotConn.Reused, upgrades, warm claims and discards, full and delta payload bytes and retries by reason. |
| Reply | Arrival to first event, first nonempty assistant text and rendered text. Also report submit to rendered text end to end. Separate tool-first cases and count timeouts and failures. |

- In future runs export each revision into a disposable tree with job-local GOCACHE and isolated homes per AGENT-RULES. Start with `rtk proxy go run ./tools/perf -sizes small -run 'load|tui' -count 3` as a smoke check. For the new scenario alternate baseline and candidate over 30 paired trials per primary cell, confirm tail changes with 100. Record hardware, power mode, Go version, fixture seed, revisions, p50 and p95. Repeat on the same host.
- Use synthetic 100 and 10,000 record sessions. Compare fresh process, reopen after close and second live turn. Cross HTTP-only and WebSocket with zero or 150 ms scripted upgrade delay and fixed 50 ms first-text delay. Vary immediate submit versus two seconds reading. Run separate cases for missing index, invalid checkpoint, idle expiry, interrupted stream, 426, transient disconnect and login replacement. Keep simulated delay distinct from real network latency.
- Proposed win for delayed cold resumes is at least 50 ms lower median submit to painted text, with p95 opening and immediate local reply regression each below the larger of 5 ms or 5%. Require unchanged effective input, no extra generation, no duplicated history on success, no extra errors or leaked sockets. Count failed trials even if excluded from latency percentiles.
- Extend `internal/engine/embedded/socket_test.go:93,139,163,203,231,250,270` for submit racing preconnect, same-session login A to B during dial, stale routing and cooldown expiry. Assert distinct sockets and no inherited previous ID or routing token. Use synthetic identities only. Check `TestCheckpointRequestEqualsFullReplay`, `TestCheckpointReadsOnlyActiveRecords` and `TestRecentRunsReservesSummaryWithoutReadingEarlierEvents`. Inspect the headless renderer for transcript before answer, cancellation and exactly one answer. Run focused race tests and normal merge gates before shipping.

## Size and risk

M for measurement, L for transport changes across repositories. Main risks are contacting a provider while reading, duplicate uploads, stalled immediate turns, incorrect login ownership and misleading improvements from moving time outside the measured interval.

## Sources

Read-only source comparison at the revisions above, local uah-core tag v0.12.0 (`1eaf1409`) and local Codex main and rust-v0.178.0 (`1009efd5`). Checked the ledger brief, perf guide, source and test assertions with `git status -sb`, `git rev-parse`, `git diff`, `git show`, `git log -1 -p` (socket change 1eaf3b78 and projection change deadb55f), `rg` and `sed`. No builds, tests, benchmarks, personal data or provider calls. All expected gains remain hypotheses.
