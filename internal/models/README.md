<!-- memoria:section id="overview" files="model.go codex.go bundled.json catalog-sources.json cmd/modelgen/main.go cmd/modelgen/merge.go cmd/modelgen/encode.go cmd/modelexport/main.go" -->
# Model catalog

<!-- memoria:export id="summary" -->
uah asks the provider which models the login can use, as Codex does: the list comes from the provider at runtime, is cached for five minutes with its ETag, and falls back to Codex's bundled catalog only when the provider cannot be asked. A new model therefore needs no uah release. When the provider's list is at hand, a model it lacks is refused with the nearest names: by `/model`, by `spawn_agent`, and as a warning in `uah doctor`; `-m` at start and the configuration's `model` are not checked: the model goes to the provider as written.
<!-- /memoria:export -->

This package holds the catalog types, the model profiles, one source per provider, the file cache, and the did-you-mean suggestions. The `/model` menu and picker, the `/model` check, the context window, `uah doctor`, `uah models`, and `-m` completion read it. The [source record](catalog-sources.json) identifies the bundled sources. The original provider behavior was checked against Codex `rust-v0.156.1` and unreal-agent v0.1.1.

1. [Models and catalogs](#models-and-catalogs)
2. [Model profiles](#model-profiles)
3. [Sources](#sources)
4. [The cache and the refresh](#the-cache-and-the-refresh)
5. [Checking a model](#checking-a-model)
6. [Extension points](#extension-points)

A `Model` keeps the Codex fields that uah uses: the ID and display name, the context window and its maximum, the reasoning levels with their descriptions and the default effort, the service tiers (`priority` is uah's `/fast`), the priority order, whether it is hidden, the ChatGPT plans, the minimal Codex client version, the apply_patch tool type, whether the model supports verbosity with its default (Codex's `support_verbosity` and `default_verbosity`), whether it takes effort updates (Codex's `supports_reasoning_effort_updates`), and, for a model that lists `persistent`, the persistent mode's texts (Codex's `model_messages.persistent_instructions` and `persistent_turn_budget`, in `Model.Persistent`; `Model.PersistentMode` and `Manager.Persistent` give them only when the level is listed and the instructions are there, and `Manager.Persistent` only from the list `Catalog` loaded for the session's login (`Manager.Loaded`), else the bundled entry, never another login's cache; see the [design record](../../docs/design/persistent-mode.md)). A `Catalog` is one provider's list and its `Origin`:

| Origin | Meaning | Can reject a model |
| --- | --- | --- |
| `live` | The provider returned it in this process | yes |
| `cached` | The provider returned it earlier; read from the cache | yes |
| `bundled` | `bundled.json`, from the ChatGPT backend's list and Codex's `models-manager/models.json` | no |
| `none` | No list is known for the provider | no |

`bundled.json` keeps Codex's shape and only the fields above, so the ChatGPT backend's answer and the bundled file share one parser. It describes OpenAI's models, so only openai-codex and openai fall back to it. The bundle keeps provider models first, stable fallbacks next and retained entries last. A model the file lacks is unknown to a session without a cached list: it gets no effort updates, no verbosity, and the default window (B5 was gpt-6.2-astra).

For client-executed MCP tool search, `Manager.ToolSearch` reads `supports_search_tool` only for OpenAI and Codex. An explicit false disables search. A missing flag can fall back to the offline catalog. The generator fills missing flags in older provider exports from the pinned stable file for exact matching IDs. A model unknown to both stays on direct tools.

### Refresh the bundled catalog

`cmd/modelgen` reads local files. It writes no credentials or provider cache and makes no network requests. Run it from the repository root. Set `work` to an empty directory outside the checkout for the two inputs. The [source record](catalog-sources.json) holds the provider date, the stable tag and commit, both file hashes, the digest of retained model metadata, the reviewed fields and the owner's model choices.

1. Choose a stable Codex release. Resolve its tag with `git ls-remote --tags https://github.com/openai/codex.git 'refs/tags/rust-vX.Y.Z*'`. Check the exact tag and use its peeled commit for an annotated tag. Download `codex-rs/models-manager/models.json` at that **commit** as `stable.json` outside the checkout.
2. Use an approved export containing just `provider` and `models` from the live OpenAI Codex catalog. With permission to refresh that login, the command below creates one. Review model descriptions and persistent-mode instructions before approving the export. Keep the two original files with the release evidence.
3. Preview the update. The tool reports the two file hashes and a separate SHA-256 digest of retained entries, new and missing fields, efforts, minimum client versions, added models and prior entries absent from either input. It fails on an unreviewed digest or field set. Check the original source for changes in tools, modalities, budgets and compatibility, including fields uah ignores. Keep profiles tied to the measured E1 results.
4. Review retained rows against the last committed bundle before approving their digest. It covers every exported field and the new ranks of those rows, or the empty list when nothing is retained. After review, update the source record. A different client version is a proposal. Change `CodexClientVersion` separately only after checking request compatibility. The default, previous model and provider fallbacks also require an explicit policy decision.
5. Run the same command with `-write`, inspect the diff, then run it with `-check` and run the tests. The outputs are `bundled.json`, the expectations and source for each model in `testdata/catalog.json`, and `internal/app/catalog_defaults.go`, which also supplies the CLI help.

```sh
go run ./internal/models/cmd/modelexport -live > "$work/provider.json"
go run ./internal/models/cmd/modelgen -stable "$work/stable.json" -provider "$work/provider.json"
```

`modelexport -live` asks the provider directly, applying that login's service tier policy before any cache or bundled lookup. With an approved saved provider response, use `-from "$work/response.json"` in place of `-live` for offline conversion. Both modes reject empty lists, missing or duplicate model IDs, duplicate JSON keys and two spellings of the same recognized field before conversion. Do not use the output of `uah models`, which can include bundled metadata.

The approved export takes precedence. The tag supplies missing entries, then the previous bundle supplies any still missing. A row without a context window leaves the choice to the next source. Generation stops if all sources lack that window. Within each source, unranked models follow ranked ones. A restricted account cannot drop a model from the bundle. uah still checks availability against that login's own list at runtime. The stable tag `rust-v0.177.1` lacks both `gpt-6.3-astra` and `gpt-reserve`.

To replay the initial pin offline, use the 13 provider rows already recorded for [item 167](../../docs/design/gpt-6-3.md). That revision stored those rows first and appended the two Daybreak models and `gpt-5.5` from the stable fallback. The count below applies only to that revision. Pair this export with the pinned stable file and run the generator with `-check`.

```sh
git show 1eafb511:internal/models/bundled.json | jq '.models |= .[:13]' > "$work/response.json"
go run ./internal/models/cmd/modelexport -from "$work/response.json" > "$work/provider.json"
```
<!-- /memoria:section -->

<!-- memoria:section id="models" files="model.go suggest.go" -->
## Models and catalogs

Lists are ordered by Codex's `priority`, lowest first; a model without a priority comes after the others. Hidden models (Codex's visibility `hide`) are accepted but menus do not offer them.

`Catalog.Metadata` finds the entry whose metadata applies to an ID in Codex's order: the exact ID, then the longest ID that starts it (`gpt-5.5-2026-01-01` → `gpt-5.5`), then the same after one simple namespace (`openai/gpt-5.5` → `gpt-5.5`). The model profiles find their row with the same matcher (`match`). `Window` uses it: the session provider's last catalog first, then the bundled one. `compaction.ContextWindow` is the one function every caller uses for a context window: `model_context_window` when it is set, then the catalog the caller passes (a `Manager.Window`), then 272,000 tokens (`DefaultWindow`). There is no process-wide catalog: `app.Setup` builds one per session (`Result.Models`) and hands it to the embedded engine, the subagents' model check, and the TUI; `uah config` uses the shipped catalog alone (`BundledWindow`), and the cached list at any age (`Cached`) for the default model.

`Catalog.Verbosity` picks a request's `text.verbosity` as Codex's `ModelClient` does (`core/src/client.rs`): a model whose entry has `support_verbosity` gets `model_verbosity` when it is set, else the entry's `default_verbosity`; any other model, or one no entry describes, gets none, and a `model_verbosity` set for it is reported as ignored (Codex warns). `Manager.Verbosity` answers from the provider's last list when it has the model, else from the bundled one, as `ApplyPatch` and `EffortUpdates` do (`models.Describing`): a list cached before a model came (for an older `client_version`) does not hide the bundled entry of a newer one. The session's warning about an ignored `model_verbosity` and `uah config` read the same entry. The bundled catalog marks every model as supporting verbosity, with `low` as the default except `gpt-daybreak-red-latest` (`high`).

`Manager.EffortUpdates` says whether a request's effort can change with a `configuration_update` item in the history ([effort updates](../engine/README.md#adaptive-effort)), as Codex's `reasoning_effort_override_enabled` (`core/src/client.rs`): on openai or openai-codex, for a model whose entry has `supports_reasoning_effort_updates`, from the provider's last list when it has the model, else the bundled one. The bundled flags come from the ChatGPT backend's list: every gpt-6 model but gpt-reserve has one; the gpt-5 models have none.

`Suggest` returns up to three near misses: the same words in another order first (`gpt-luna-6` → `gpt-6-luna`), then an edit distance within a third of the ID's length.
<!-- /memoria:section -->

<!-- memoria:section id="profiles" files="profile.go profiles.go model.go" -->
## Model profiles

Models count tokens differently, and they accept different changes to the history. A `Profile` keeps these facts for one model family, in one table, `profiles.go`. Each row has a comment that names its source.

| Field | Meaning |
| --- | --- |
| `Family` | The start of the model IDs that the row is for, such as `gpt-6.2`. The default row has `""`. |
| `Window` | The context window. It comes from the catalog, not from the table: `Manager.Profile` reads the session provider's catalog and `BundledProfile` reads the shipped catalog. When no catalog knows the model, it is `DefaultWindow` (272,000 tokens, as Codex). |
| `BytesPerToken` | The bytes of text in one token, for estimates. It is 4 on every row (Codex's estimate). |
| `ReasoningBytesPerToken` | The bytes of a reasoning item's encrypted content for one reasoning token, used when the response's reasoning tokens are not known. 0 means Codex's estimate from the length. It is 32 on gpt-6.2 and later models (B3, measured on gpt-6.2), else 0. |
| `EditsInPlace` | True when earlier history may change without losing the model's reasoning: an old tool output replaced by a stub, or whole items deleted. False means that any change before a reasoning item loses it. On gpt-6.2, an edit in place (E1) and a deletion of whole model responses (B1's live test) both make the server drop every later reasoning item (`prefix_mismatch`). On gpt-6.3, E1 gave the same result for an edit in place. |
| `ReplaysReasoning` | True when the reasoning of earlier turns goes to the model and counts as input. Before GPT-5.6, the server drops it. |

`ProfileFor(model)` finds the row with the catalog's matcher, but ignores case: the exact family, then the longest family that starts the ID, then the same after one simple namespace. A model that no row matches gets the default row: Codex's estimate, edits in place, and all reasoning counted, which is what uah did before the table. The `gpt-` row catches OpenAI models that no other row names, such as gpt-6.4, gpt-6.10, or gpt-7, and treats them as gpt-6.2 and gpt-6.3, the newest measured models. The `gpt-4`, `gpt-daybreak`, and `gpt-oss` rows keep older, unknown, and open-weight GPT models out of it. Only gpt-6.2 (E1, B1, B3) and gpt-6.3 (E1, ledger item 167) are measured; the other rows come from the research report.

Today, `compaction.EstimateTokens` reads the default row's `BytesPerToken`, `/context` (`internal/contextusage`) reads the row of the request's model, and `compaction.DefaultContextWindow` is `DefaultWindow`. Compaction reads `EditsInPlace` (`compaction.EditsInPlaceSafe`, for elision) and `ReasoningBytesPerToken` (the `Estimator`), from the [B1 and B3 measurements](../../docs/design/compaction-quality/README.md#fixes-behind-the-comparison). Nothing reads `ReplaysReasoning` yet. The design is in [One model profile](../../docs/design/model-profile.md).

### Change a row or add a model

1. Open `profiles.go`. Find the row whose `Family` starts the model ID. If two rows start it, the longer one applies.
2. To change how uah treats that family, change the value in that row. Write the source in the comment above the row: a document link, an experiment (such as E1), or the research report.
3. To give a model its own values, add a row. Use the shortest family that is correct, such as `gpt-6.3`. Keep the rows sorted by family. If the family is a prefix of another family that must not share the row, end it with a dash (`gpt-6-` does not match `gpt-6.1-sol`, and `gpt-6.1-` does not match `gpt-6.10-sol`).
4. Do not put a window in a row. The window comes from the catalog.
5. Add the model to `TestProfileFor_MatchesTheFamily` in `profile_test.go`, and run `go test ./internal/models`. The tests check that the rows are sorted, that there is one default row, and that every value is positive.
<!-- /memoria:section -->

<!-- memoria:section id="sources" files="source.go providers.go" -->
## Sources

A `Source` lists one provider's models for one login. `NewSource` builds it from the engine's configuration: the base URL (`--base-url`, `UAH_LLM_BASE_URL`), then `UAH_LLM_API_KEY`, then the provider's key variable. `Endpoints` derives from `provider.All()` in uah-core. A test checks it against the engine's provider table.

| Provider | Request | Notes |
| --- | --- | --- |
| openai-codex | `GET {base}/models?client_version=0.177.1` | The ChatGPT backend, as Codex asks it for a ChatGPT login. It sends the engine's headers: `Authorization: Bearer`, `ChatGPT-Account-ID`, `originator` and `User-Agent` set to `uah-core`. The credentials come from `internal/engine/codexauth`, as for the engine: its transport sets them on each request and renews them once after a 401. The base URL must be the backend or a loopback address. |
| openai | `GET {base}/models` (`/v1/models`) | Bearer key. The list has no metadata, so the bundled catalog fills it for known IDs, as Codex merges a list over its bundled models. |
| openrouter | `GET {base}/models` (`/api/v1/models`) | Reads `context_length`. The key is optional because the list is public. |
| fireworks | `GET {base}/models` (`/inference/v1/models`) | Bearer key. Reads `context_length` when the list has it. |
| ollama | `GET {host}/api/tags` | The models pulled locally. The base URL loses its `/v1`. |

The Codex catalog is also the authority for `/speed ultrafast`: the exact model must advertise the tier for this login. For a workspace or unknown plan, uah reads the authenticated `/wham/config/bundle` requirements before offering it; a failed policy check removes Ultrafast but leaves the other speeds available. The cache identity includes the reported plan and client version.

`client_version` is pinned independently of the bundled catalog, because the backend can gate new models on it; Codex sends its own version (`client_version_to_whole`). See [Refresh the bundled catalog](#refresh-the-bundled-catalog) for the approved inputs. No request follows a redirect, so credentials go only to the configured host. The ETag comes from the response header.
<!-- /memoria:section -->

<!-- memoria:section id="cache" files="cache.go manager.go" -->
## The cache and the refresh

`Manager.Catalog` follows Codex's `RefreshStrategy`:

- `OnlineIfUncached` uses a fresh cache, else it asks the provider. The TUI, `spawn_agent` validation, and session setup when no model is named (to pick the default, as Codex does) use it.
- `Online` always asks the provider. `uah doctor` and `uah models --refresh` use it.
- `Offline` never asks. It reads the cache at any age, else the bundled list. Session setup with a named model uses it, so that session does not wait on the network.

The cache is one file per provider, `<state-dir>/models/<provider>.json`, written through a temporary file and a rename. A file of another version is a miss; version 2 added the models' verbosity, version 3 `supports_reasoning_effort_updates`, and version 4 the persistent mode's texts. An entry is fresh for 300 seconds (Codex's `DEFAULT_MODEL_CACHE_TTL`). Each entry keeps the ETag, and a stale entry is revalidated with `If-None-Match`; a `304` renews it. An entry holds an identity: a SHA-256 of the provider, the base URL, and the account ID or API key. Another login therefore misses the cache, and the file holds no secret, as Codex scopes its cache by provider and auth. A refresh is bounded to five seconds (Codex's refresh deadline). When it fails, the manager returns the cache at any age, else the bundled list, with `Err` set. One refresh runs at a time for each provider.

Shell completion calls `Cached`. It reads the provider's file without reading credentials or calling the network, else it uses the bundled list.
<!-- /memoria:section -->

<!-- memoria:section id="calls" files="manager.go" -->
## Checking a model

Only a list from the provider (`live` or `cached`, not empty) can refuse a model. With the bundled list or no list, any model passes as before, so a model newer than uah still works.

- `Catalog.Check` gives the `/model` wording: "gpt-luna-6 is not available on openai-codex; did you mean gpt-6-luna?"
- `Manager.Validate(ctx, provider, model)` is for `spawn_agent`. It uses `OnlineIfUncached` and gives Codex's wording plus the near misses: "Unknown model \`gpt-luna-6\` for spawn_agent. Available models: gpt-6.3-astra, gpt-6.2-sol, gpt-6.2-astra, gpt-6.1-terra, gpt-6.1-sol. Did you mean \`gpt-6-luna\`?"

Both return an `*UnavailableError` that matches `ErrUnavailable`, with the suggestions and the first five visible models as fields.
<!-- /memoria:section -->

<!-- memoria:section id="extending" files="source.go modelstest/modelstest.go" -->
## Extension points

- Add provider defaults in uah-core's `harness/llm/provider`. `NewSource` uses `/models` and `parseOpenAI` by default. Give it a dedicated path only for a different protocol or login. Verify the provider and model list tests.
- Tests use `modelstest`: a fixed `Source` and a manager with a temporary cache, so they never call the network.
<!-- /memoria:section -->
