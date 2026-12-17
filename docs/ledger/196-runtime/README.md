# 196 · One reusable runtime

[Ledger](../LEDGER.md#196--one-reusable-runtime) · [MCP decisions](../189-mcp-upgrade/README.md) · [Measurements](measurements.md) · [Raw samples](measurements.json)

[uah-core v0.14.0](https://github.com/viktordanov/uah-core/releases/tag/v0.14.0) combines the uagent supervisor and the runtime in one Go module. The uah product stays separate. [UAH v1.24.0](https://github.com/viktordanov/uah/releases/tag/v1.24.0) includes this migration and MCP discovery.

1. [Local branches](#local-branches)
2. [Try the preview](#try-the-preview)
3. [Maintain providers and bindings](#maintain-providers-and-bindings)
4. [Checks and handoff](#checks-and-handoff)

## Local branches

These revisions identify the development builds. The release uses the public module tag.

| Repository | Start | Branch | Tested code | Role |
| --- | --- | --- | --- | --- |
| uah-core | `1eafdc1f` | `ledger/196-core` | `1eaf03db` | Runtime, supervisor, both commands and the OpenAI binding workflow |
| uagent | `1eaf01a8` | `ledger/196-compat` | `1eaf013` | Local experiment with the old import paths. Excluded from the release |
| uah | `1eaf5bee` | `ledger/196-runtime` | `1eaf07c0` | One runtime dependency, product wiring and integrated MCP change |
| uah | `1eaf718e` | `ledger/189-mcp` | `1eafdc52` | Merged into the application branch at `981c9fde` |

```text
uah
|-- login, model catalog, policy, approvals, MCP, sessions and UI
`-- uah-core
    |-- run/{core,harness,stream}   uagent supervisor and event stream
    |-- harness/                   coordinator, store and operation loop
    |-- harness/llm/               provider defaults and Responses clients
    `-- cmd/                       uagent and uah-core-runner

new imports for uagent users --> uah-core/run
```

The embedded host runs in process. Standalone `uagent` still supervises a runner. Both use the same event types, locks and records. Old library users can stay on [uagent v0.10.1](https://github.com/viktordanov/uagent/releases/tag/v0.10.1) or replace the import prefix `github.com/viktordanov/uagent/` with `github.com/viktordanov/uah-core/run/`. Keep the supervisor's Apache License 2.0 and notice alongside the MIT runtime license.

## Try the preview

Build against the version in `go.mod` from the uah checkout. No sibling repository is required.

```sh
trial=$(mktemp -d)
GOWORK=off go build -mod=readonly -trimpath -o "$trial/uah" ./cmd/uah
"$trial/uah" --version
UAH_HOME="$trial/home" "$trial/uah"
```

A fresh home keeps preview history separate. To try [MCP tool search](../../configuration.md#64-tool-search-tool_search), use a home with a configured server and add its exact name to the list. For a server named `docs`, use the following setting.

```toml
[tool_search]
defer_servers = ["docs"]
```

Search is off by default. Check `uah config` for the effective list. Only supported OpenAI and Codex models use search. The bundled snapshot confirms 14 of 16 models, including `gpt-6.2-sol`. It lacks a search flag for `gpt-6.3-astra` and `gpt-reserve`, so these stay direct unless active provider metadata confirms support. Explicit false wins. Naming the server in a prompt keeps its eligible tools direct. Search can add a model round trip. It changes neither startup nor permission checks.

Set `defer_servers = []` in the last applicable layer to restore direct definitions. To leave the trial, use the previous binary and its own home. Keep histories created with search in the trial home. Forward reading of new operation data by older releases has not been verified. No plugin runtime, grouped skill changes or MCP background tasks are included.

## Maintain providers and bindings

1. **Provider defaults** live in `uah-core/harness/llm/provider/catalog.go`. Start there for a compatible keyed Responses endpoint. `clients.ResponsesConfig` and `clients.OpenResponses` share the transport-independent behavior. Add a dedicated client only for differences. In uah check model listing, account rules and `TestClients_MatchTheRunner`.
2. **OpenAI API bindings** live in `uah-core/internal/openaiapi`. Run `make openai-check` to reproduce the pinned output. Use `make openai-check OPENAI_REV="$revision"` to try a full upstream commit in scratch. Inspect the reported digest and changes. Only `make openai-update OPENAI_REV="$revision" OPENAI_SHA256="$digest"` promotes the schema, pin and generated types after testing. See `third_party/openai-openapi/README.md` in core.
3. **Model capabilities** stay in the [uah model workflow](../../../internal/models/README.md). The [upstream review tool](../../../tools/upstreamreview/README.md) checks `supports_search_tool` as a boolean. Generating API types never updates the model bundle.

The candidate schema `27e732009b7d2ffe7c642241a9c95e1799432550` exposed generated type changes in web search and tool search. The adapters now work with both the existing pin and that revision. The trial promotion ran only in a disposable checkout. The committed pin stays at `dc708bbe9a149bc35132c567ef3a3fdd7a24ab49`.

## Checks and handoff

The 17 December review found four reproducible problems. Switching models now recounts direct schemas, refreshed provider metadata can disable search, local summaries drop search data before trimming and late function results keep their original call type. A follow-up exposed two more cases. Resuming without search now counts direct schemas even when search was never called. In older inputs that omit the call type, a loaded schema identifies the search reply when the earlier function finishes first.

All original probes passed on the updated code. The final scoped `uah review` reported no findings. The reconnect warning behaved the same on the baseline and candidate, so it needed no change. All three builds and the race suites passed across 58 application, 26 core and 5 compatibility packages. The updated application passed native and Linux lint. The packaging rehearsal and performance samples below are from the earlier preview.

- **Runtime and legacy API.** Core passed `make test check build`, pinned generation and candidate wire and runner tests. Both standalone names installed from a private file proxy. The old import path built unchanged uah sources and passed six integration tests. The compatibility module passed race tests, native and Linux lint, and its pinned Memoria check.
- **Application.** The full uncached race suite passed all 58 packages with tests. The CI-pinned linter v2.15.0 reported zero issues on macOS and Linux. The installed v2.16.0 reported the same four `errchkjson` findings on the unmodified baseline and candidate in `embedded/images.go`, `tools/agentbench/bench/run.go` and `tools/compactprobe/main.go`. Those files are outside the change.
- **Rehearsal.** Temporary module versions in a file-only proxy exercised `go mod tidy`, `go mod verify`, `go install`, the application build and all tests without replacements. All four core and four application archives passed checksums and layout checks for arm64 and amd64 on macOS and Linux. Native versions ran on macOS arm64. Other targets were cross-built. No public module, tag, package or release was created.
- **Limits.** Tests used scripted providers, synthetic history and local MCP servers. The rehearsal excluded hosted CI and live provider calls. The code reviews used read-only snapshots and OpenAI through `uah review`. The [measurement record](measurements.md) separates startup, replay and MCP costs.

The release integration at `1eaf1231` combines #21 with the runtime branch. It pins the [tested core](https://github.com/viktordanov/uah-core/actions/runs/50180804426) at `1eafb2de` through the public module proxy and drops the local replacement. The old module ends at v0.10.1. Use [the release guide](../../releasing.md) for future version changes.
