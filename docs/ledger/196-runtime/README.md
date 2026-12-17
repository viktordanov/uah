# 196 · One reusable runtime

[Ledger](../LEDGER.md#196--one-reusable-runtime) · [MCP research](../189-mcp-upgrade/README.md)

## Local branches

| Repository | Starting revision | Branch | Goal |
| --- | --- | --- | --- |
| uah-core | `1eafdc1f` | `ledger/196-core` | Bring in the supervisor, unify provider definitions and check API updates |
| uagent | `1eaf01a8` | `ledger/196-compat` | Keep old imports and the standalone command usable |
| uah | `1eaf5bee` | `ledger/196-runtime` | Consume a single library version and integrate the MCP changes |
| uah | `1eaf718e` | `ledger/189-mcp` | Upgrade MCP and add opt-in discovery on top of the new imports |

Keep the work separate from the v1.24 draft. Preserve both command names, the existing session and event formats, and the original license notices. Keep the supervisor as a package within core. The embedded host stays in process.

## Checks

1. Build the original CLI first. Use the same binary twice to measure variation on 16 short sessions and four long sessions. Compare the candidate with the same scripted Codex WebSocket workload. Match both request hashes per worker.
2. Run the existing supervisor tests and test a separate program importing the old module. Install both commands in an isolated home. Check the release layout without publishing any module or tag.
3. Exercise provider defaults through the runner, application and command line. Check generated OpenAI bindings against a pinned fixture and a candidate revision in scratch. Keep promotion explicit.
4. For [item 189](../189-mcp-upgrade/README.md), verify tool identity and approvals through the model and scripts, compare schema costs and keep normal short calls direct. The owner excluded plugins and MCP background jobs.
5. Check documentation, race tests, lint, packaging and local merges. Leave a local trial, evidence and a rollback path.
