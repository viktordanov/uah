# 189 · MCP, skills and plugin hooks

- [research.md](research.md) compares the Go harness, MCP and Codex and proposes a sequence for [ledger item 189](../LEDGER.md#189--mcp-skills-and-plugin-hooks).

## Implementation scope

The owner selected the MCP SDK upgrade, a single filtered tool catalog, opt-in discovery, and reliability and performance checks. `ledger/189-mcp` was integrated locally into [item 196](../196-runtime/README.md) at `981c9fde`. Plugins and MCP background jobs are excluded. Grouped skills remain a research topic.

## What changed

One filtered run catalog now serves the model, `uah tool`, policy checks and restored operations. [Tool search](../../configuration.md#64-tool-search-tool_search) is off by default. A supported model can retrieve up to eight definitions from selected servers. Each actual call still needs the same approval. A lost reply retires the closed connection without repeating a possibly completed call.

The [measurement record](../196-runtime/measurements.md) covers the Go SDK v1.9.1 regression test, schema size, lookup cost and the extra round trip. The research linked above records the earlier options.
