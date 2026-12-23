# 199 · Can uah reclaim space from existing usage records?

## Summary

Yes, in a synthetic history. The repeated data is part of the session and event logs. Deleting those files would lose the conversation. [uah-core v0.16.1](https://github.com/viktordanov/uah-core/releases/tag/v0.16.1) at `1eaf14fd` filters new writes only (`harness/coordinator/usage.go:12`). This initial trial used fixture-only edits. [Item 201](../201-usage-prune/verification.md) now tests the cleanup command separately.

## New writes

[Issue #26](https://github.com/viktordanov/uah/issues/26) traced quadratic growth to a per-item map repeated in each log on every turn. Core keeps the direct response intact and omits only `attribution.items` when recording usage. UAH v1.24.4 pins that module. To check the shared behavior, run `go test -race -count=1 -run TestRunOmitsPerItemAttributionFromSessionAndEvents ./cmd/internal/agentrunner` in the core checkout at v0.16.1.

The loopback Codex trial added four synthetic items per turn. At 64 and 128 turns UAH wrote 3.51 and 13.60 MB across the two logs with the old writer. With the new writer it wrote 165 and 325 kB. Each log grew 1.97× in UAH and 2.00× in the standalone runner. At 2,367 items a single raw usage record fell from 476,095 to 318 bytes. Both runners resumed older files without changing their prefixes. All 778 responses kept the tool estimate of 217 tokens in both logs.

## Historical cleanup design

The trial proposed extending `uah sessions prune` with `--usage-items`. At the tested revision the command targeted managed Go caches and idle scratch (`cmd/uah/sessionsprune.go:25`). Start with a read-only estimate of reclaimable bytes in both logs. Require explicit consent for any rewrite. Skip active or ambiguous files. Preserve every field except the model usage map `attribution.items`, including the [tool estimate](../../../internal/compaction/estimate.go#L92). [Token statistics](../../../internal/usage/tokstats/collect.go#L33) use indexed run totals and separate compaction and advisor records. Keep all three.

## Check on 2026-12-21

Tested `viktordanov/uah` at `1eaf0c5b` with uah-core v0.16.0. These measurements describe a deliberately large synthetic map. Actual savings depend on what the provider recorded.

1. In a disposable Go overlay, extend `testing/fakellm/fakellm.go:588` to return `attribution.request_fields.tools.input_tokens = 7` and 2,048 `attribution.items` keys `message_%04d`. For item `i` starting at zero, set `input_tokens = i+1` and `cached_tokens = i`.
2. Follow `internal/engine/embedded/compact_test.go:44`. Send a prompt, compact, then send another prompt that appends one line to a temporary file. Close the session. Keep its summary and checkpoint. Capture `session.Load` and `tokstats.Collect`.
3. In those synthetic files only, omit the exact fixture map from the session and both event logs. Six occurrences saved 699,462 bytes each trial. The first of three trials went from 715,753 to 16,291 bytes. Both loaded runs and all three statistics entries were identical before and after.
4. Fork at the command using `internal/engine/embedded/fork_projection_test.go:20`. Resume both branches. Both retained the summary and recent prompt. The command file still held one line. A second fixture based on core’s golden session also retained the tool estimate and an unrelated large integer named `items`.

The trial identified the need for an exclusive idle-session check, a bounded streaming reader, safe file replacement, recovery after interruption and tests for stale [checkpoint offsets](../../../internal/engine/embedded/resume.go#L133). The fixture only tested completed rewrites of known data.
