# Measurements for items 196 and 189

[Runtime migration](README.md) · [Raw samples](measurements.json)

1. [Many processes](#many-processes)
2. [Resuming identical files](#resuming-identical-files)
3. [MCP tools](#mcp-tools)
4. [Reliability](#reliability)

On 2026-12-17, the comparison used Go 1.27.5 on an Apple M4 Max, macOS arm64, on AC power. The test workers used `GOMAXPROCS=2`, disposable homes, scripted loopback providers and synthetic files. Values below are medians. These tests measure local work and request size. Live model latency, token prices, server startup savings and battery life were outside the test.

## Many processes

The baseline used uah `1eaf5bee`, uah-core v0.13.0 and uagent v0.10.1. The candidate used uah `1eaf74ec` and uah-core `1eafbb4`. The unstripped CLI grew from 49,770,258 to 50,038,770 bytes (+0.54%). Both builds used `go build -trimpath -mod=readonly -p 4 -o "$binary" ./cmd/uah`.

The [concurrent instance test](../../../tools/perf/perf/instances_internal_test.go) launched separate CLI processes. Each resumed a session and sent two prompts over one Codex WebSocket. Request hashes matched by worker and turn in every accepted group. Adding discovery to the built-in skill description changed the first request with discovery off. Keeping the instructions inside the skill restored parity.

Each row below represents eight groups per build. The second pass reversed binary order. Memory and CPU are totals for a whole group. Final memory is measured after the second turn settles. Peak is sampled during that turn. Second turn is elapsed time until all workers answer. CPU includes process startup and shutdown. An arrow runs from baseline to candidate.

| Workers and records each | Final MiB | Second peak MiB | Second turn ms | CPU ms |
| --- | ---: | ---: | ---: | ---: |
| 16 × 108 | 316.2 → 318.6 | 333.9 → 336.5 | 164.2 → 163.4 | 2,088.7 → 2,070.7 |
| 4 × 10,002 | 126.7 → 126.8 | 469.0 → 475.6 | 335.1 → 340.5 | 2,265.5 → 2,273.8 |

A control run used the baseline twice, with four groups per side. The two sides measured 184.6 and 167.6 ms for the short second turn and 471.8 and 460.3 MiB for the long second peak. The candidate's second peak was slightly higher in both workloads. The results support keeping the change for its maintenance and MCP benefits. They give little evidence for a general speedup.

To repeat, use the same test binary for both CLI paths. Run a control with the same CLI on both sides, then swap the two paths for the second comparison.

```sh
go test ./tools/perf/perf -count=1 -run '^TestConcurrentInstances$' -v -args \
  -instances-before "$before" -instances-after "$after" \
  -instances-transport codex-ws -instances-size small -instances 16
```

For the other workload use `-instances-size large -instances 4`. In the data, `start` is the control. `match` and `reverse` use the actual build as the source label, including when the arguments were reversed. The fixture varies across invocations. Compare wire bytes within one invocation.

## Resuming identical files

[BenchmarkRuntimeResume](../../../tools/perf/perf/runtime_internal_test.go) records a fresh template per process. Long histories from separate runs varied from 32 to 46 MB. A temporary test overlay reused five baseline fixtures at a fixed path for both builds. Preparation, restoration, GC and cleanup ran outside the timer. The timed interval started at session open and ended after one text turn. The loopback server hashed the request. Each build ran eight interleaved groups of two iterations per case.

The `locked` series copied every file. A copied log has a new file identity, so its checkpoint misses. The `warm` series kept the original log inode, verified the prefix digest after each turn, truncated only the synthetic append and restored the original sidecars. The replay case removed the checkpoint before measurement. All five request hashes matched between builds and across these two series.

| Case, original file identity | Request bytes | Turn ms | Allocated bytes per turn |
| --- | ---: | ---: | ---: |
| Short | 271,982 | 34.2 → 34.3 | 5,643,712 → 5,647,930 |
| Single 2 MiB answer | 2,138,625 | 53.7 → 54.6 | 27,894,712 → 27,896,792 |
| Long | 20,606,672 | 241.7 → 240.4 | 154,508,178 → 154,523,022 |
| Compacted, valid checkpoint | 79,656 | 111.2 → 107.5 | 24,874,960 → 24,880,458 |
| Compacted, forced replay | 79,656 | 210.1 → 214.0 | 104,763,844 → 104,763,936 |

The allocation difference stayed under 0.1% for each fixture in both series. These byte counts cover all allocations over a turn. They differ from resident memory. The core WebSocket frame benchmark also stayed close at 500 turns (3.387 → 3.384 ms and 65 allocations on both builds).

## MCP tools

The [catalog benchmark](../../../internal/engine/embedded/mcprun_bench_test.go) compared the same input after the SDK upgrade and before the shared view (`1eaf9de8`) with the integrated view. Each operation ran five times for 250 ms. Offering tools includes building the view. Policy and script lookups reuse it. These are local operations on ready tools, with no server call in the timed loop.

| Local operation | ns/op | B/op | Allocations |
| --- | ---: | ---: | ---: |
| Offer 0 | 1,108 → 1,022 | 4,152 → 4,168 | 30 → 30 |
| Offer 8 | 1,472 → 1,257 | 5,544 → 4,936 | 34 → 31 |
| Offer 512 | 17,962 → 13,088 | 102,317 → 53,323 | 40 → 31 |
| Policy lookup, 512 | 19,924 → 111 | 102,285 → 128 | 40 → 1 |
| Script describe, 512 | 15,423 → 73 | 53,224 → 48 | 38 → 1 |

A map for every large catalog made setup slower. The final implementation uses binary search for sorted names and allocates an extra index only if escaping or hashing changes their order.

Search is new. The first prototype collected matches and repeatedly allocated space for lowercased descriptions. With 4,096 matching descriptions the bounded version kept the best eight and reused a buffer. Allocation fell from 357,968 bytes and 4,112 allocations to 456 bytes and five allocations. Elapsed time rose from 0.30 to 0.45 ms per search. This trade keeps memory bounded during broad queries. Query benchmarks used four runs of 180 ms.

[Discovery payload test](../../../internal/engine/embedded/mcpsearch_test.go) with 512 extra tools measured the serialized `tools` array. The direct request included 534 definitions and 118,048 bytes. Opting in sent ten definitions and 5,906 bytes, a 95.0% reduction. A single hit added 487 bytes to the next input and required an extra model round trip. Small, frequently used servers can stay direct. All servers still start and list their tools normally.

```sh
go test -run '^$' -bench '^BenchmarkMCPRun$' -benchmem -count=5 -benchtime=250ms ./internal/engine/embedded
go test -run '^$' -bench '^BenchmarkMCPSearch$' -benchmem -count=4 -benchtime=180ms ./internal/engine/embedded
go test -run '^TestEmbedded_MCPDiscoveryPayload$' -v -count=1 ./internal/engine/embedded
```

## Reliability

The three server restart tests passed 45 of 45 runs on SDK v1.8.0. Immediately after the v1.9.1 upgrade, 35 of 45 runs failed. A closed connection can mean the server acted and the reply was lost. The manager now retires that connection immediately. A later call can wait for restart. Only an explicit expired HTTP session gets one retry.

After the fix, twenty repetitions of the three restart tests and `TestLostReplyNeverReplaysAndRetiresSession` passed (80 of 80). Discovery tests cover approvals, model support, policy changes on resume and a four-request Codex exchange that retains the WebSocket and continues each response. These checks use the local Go SDK fixtures.
