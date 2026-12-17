<!-- memoria:section id="overview" files="main.go manifest.json" -->
# Review a Codex release

<!-- memoria:export id="summary" -->
`upstreamreview` compares two pinned Codex releases with uah's prompt, review rubric, tool contracts and bundled model metadata. It prints one offline review queue with proposed three-way merges and leaves the checkout unchanged.
<!-- /memoria:export -->

1. [Collect the inputs](#collect-the-inputs)
2. [Read the queue](#read-the-queue)
3. [Check a new release](#check-a-new-release)

The [manifest](manifest.json) compares [rust-v0.159.1](https://github.com/openai/codex/tree/8e68a98ef03cdde76d2e6800791ebdf1b3b95b24), the source of uah's [base instructions](../../docs/design/system-prompt.md), with [rust-v0.177.1](https://github.com/openai/codex/tree/68bee04c62461278e97c4b88a9b04770aaa8539b). It records both tags and commits, the SHA-256 of every source file at both commits, the license, each selector, its local counterpart and the local decisions to retain. The prompt model identifies the source text independently of uah's default model.
<!-- /memoria:section -->

<!-- memoria:section id="usage" files="main.go manifest.go manifest.json" -->
## Collect the inputs

The command runs offline. Collect the public files separately on a connected machine using Git, jq and curl. From the repository root, use a fresh directory outside the checkout and inspect the manifest before downloading.

```sh
manifest=tools/upstreamreview/manifest.json
fixtures=$(mktemp -d)
git ls-remote https://github.com/openai/codex.git \
  'refs/tags/rust-v0.159.1' 'refs/tags/rust-v0.159.1^{}' \
  'refs/tags/rust-v0.177.1' 'refs/tags/rust-v0.177.1^{}' > "$fixtures/refs.txt"
cat "$fixtures/refs.txt"
jq -r '.base, .candidate' "$manifest"
```

Compare both `^{}` lines with the full commit IDs. These lines resolve annotated tags to commits. Fetch each file by that commit and preserve the original bytes.

```sh
for sha in $(jq -r '.base.commit, .candidate.commit' "$manifest")
do
  jq -r '.files[].path' "$manifest" | while IFS= read -r source_path
  do
    curl -q -L --proto '=https' --proto-redir '=https' --fail --create-dirs \
      -o "$fixtures/$sha/$source_path" "https://raw.githubusercontent.com/openai/codex/$sha/$source_path" || exit 1
  done
done
```

Keep `refs.txt` and both commit directories together. The checker verifies consistency with the trusted manifest. A local file of refs alone cannot authenticate a tag or its publisher. The checker requires both Apache-2.0 licenses and notices to match uah's copies. It checks the source link, OpenAI copyright and Apache-2.0 license statement together in the [OpenAI Codex section](../../THIRD_PARTY_NOTICES.md#openai-codex). A credit in another project's notice cannot satisfy that check.

Build from the checkout and pass the collected directory. Use `--root` for a different uah checkout. Git must be on `PATH` for the comparisons.

```sh
go build -o "$fixtures/upstreamreview" ./tools/upstreamreview
"$fixtures/upstreamreview" --fixtures "$fixtures"
"$fixtures/upstreamreview" --fixtures "$fixtures" --json --details
```

| Exit | Meaning |
| --- | --- |
| 0 | Queue complete. Changes marked `review` still need a decision. |
| 1 | Queue complete with at least one blocked entry. |
| 2 | Invalid input, provenance failure or command error. Check stderr. |

The pinned pair should exit 1. The rubric, patch grammar and patch declaration match, the shell and question declarations need review, and the prompt and metadata are blocked. The prompt has an overlapping edit. The catalog adds `allow_only_chatgpt_workspace_executor`, `allow_only_codex_cloud_agent_orchestrator` and `model_messages.apps`. The two sources also disagree on `gpt-6.2-sol.service_tiers`. The local bundle keeps `priority` and `ultrafast` while the new upstream row lists only `priority`.
<!-- /memoria:section -->

<!-- memoria:section id="diff" files="compare.go rust.go registration.go git.go catalog.go main.go" -->
## Read the queue

`--json` includes provenance and exact values for selected fields. `--details` adds upstream text diffs and the diff from the local copy to the preview. Git runs in a private temporary directory and prints the result of `merge-file --diff3`. No change is applied.

- **Prompt, rubric and patch grammar.** The prompt selector looks up a unique model slug and its `model_messages.instructions_template`. The base must match uah's verbatim reference. Git combines each local text with its base and candidate. A conflict, changed local digest or failed keep/exclude check blocks the preview. With `--details`, the diff between upstream texts remains available even if a local check fails. Preserve the [nine local edits](../../internal/instructions/default_prompt.diff) and try any proposed prompt change in [P7](../agentbench/README.md) before adoption.
- **Tool declarations.** Each selector matches a Rust declaration line outside comments and multiline strings. For Go, `local_symbol` identifies the wire-name constant and `registration` names the file that installs it. The checker follows the returned slice in the standalone `toolNames` function and the `StaticDefinitions` method on each declared `receiver` type. The named `constructor` must return that registry value, forwarding its input registry and offer argument. A discarded wrapper, missing offer flag or method on a different receiver blocks review. The checker verifies these declarations in the specified file. The wire tests exercise the calling code. Bash must appear in the enabled names before the request’s disallow filter. The patch and question registries must append a `tool.Definition` with the expected name to the inherited slice when offered. A different control flow, a shadowed name or a discarded declaration blocks the entry until the check is updated. It takes the Bash constant from the uah-core version linked into the checker, so build it in the checkout you are reviewing. A lost declaration with one plausible replacement flags a possible rename. Counts highlight changes to namespaces, arguments and asynchronous tools. uah keeps its Go implementation, wire names and permission checks. Source matches alone cannot establish runtime behavior.
- **Model metadata.** The checker compares selected JSON fields by slug and records local overrides, omissions, additions and removals. If a new upstream slug is already bundled, the queue shows both values for each selected field and flags conflicting additions. It compares service tiers by ID, the field the bundle keeps. When supplied, `supports_search_tool` must be a boolean. Window sizes must decode as signed 64-bit integers and priority as a Go `int`. Decimal and exponent forms such as `10.0` and `1e1` block review. Unknown field names are relative to the base release across the catalog root, models, model messages, reasoning levels and service tiers. The comparison preserves array order and distinguishes missing from null. Upstream selectors use exact spelling. For the local bundle the checker follows the runtime decoder’s case matching, including nested fields. Multiple spellings of one field such as `context_window` and `CONTEXT_WINDOW` make the input ambiguous and stop the command with exit 2. The [model catalog](../../internal/models/README.md) owns generation and default decisions. This command uses only the approved bundled copy and the two public snapshots.

The queue checks that the named Go tests exist. Run those tests separately to check actual requests and responses.

```sh
go test ./tools/upstreamreview
go test -run '^Test(DefaultPrompt|Instructions_IsCodexsRubric|Tool_GrammarIsCodexs|Patch_IsCodexsCustomTool|Embedded_RunsToolsAndAnswers|Questions_Offered)$' \
  ./internal/instructions ./internal/codereview ./internal/patch ./internal/engine/embedded
```
<!-- /memoria:section -->

<!-- memoria:section id="extending" files="manifest.json manifest.go compare.go catalog.go" -->
## Check a new release

Copy the manifest and keep the base that matches the approved prompt reference. Replace the candidate with a stable `rust-vX.Y.Z` tag, its peeled commit and independently checked SHA-256 values for the same paths. Collect the new refs and files as above. Pass `--manifest path/to/copy.json` to the existing binary, or rebuild after editing the embedded manifest.

Resolve missing paths, selectors, unknown fields and overlapping edits individually. Keep the existing attribution and recheck the wire tests when any declaration moves. Update local hashes only after reviewing the corresponding local changes. Keep downloaded snapshots and previews out of the repository.
<!-- /memoria:section -->
