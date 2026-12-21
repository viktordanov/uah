# 200 · Terminal visuals and Codex instructions

## Summary

Keep one UAH base. The local change relaxes both ASCII rules. Codex still ships both in a [TUI addendum](https://github.com/openai/codex/blob/def35dcf1e9d26e96d542cbe87d9db15d088cb6b/codex-rs/tui/src/terminal_visualization_instructions.rs#L4-L28) whose [feature defaults off](https://github.com/openai/codex/blob/def35dcf1e9d26e96d542cbe87d9db15d088cb6b/codex-rs/features/src/lib.rs#L2438-L2443). UAH incorporated them directly in `internal/instructions/default_prompt.md:110–113`. A catalog refresh alone leaves the conflict intact.

## What must be done

**Ready for owner review.** On `ledger/200-prompt` at `1eaffb56`, the user’s requested format comes first, followed by skill and project preferences. The default allows connected trees (`├──`, `│`, `└──`) and keeps plain ASCII for requests or limited displays. The terminal already counts box drawing as one cell (`internal/tui/term/screen.go:331–360`). Export guidance and the short-answer exception stay in place.

**Verified locally.** UAH’s adapted prompt shrank from 19,729 to 19,592 UTF-8 bytes. The nine hunks still reconstruct it exactly from the unchanged 21,779-byte upstream copy. The comparison manifest guards the new defaults (`tools/upstreamreview/manifest.json:57–82`). The captured model request contained the project’s connected-tree preference in system instructions, a mentioned skill’s branches in developer context and an explicit plain ASCII override in the user message (`internal/app/systemprompt_test.go:124–152`). Custom prompt and disabled-question variants passed separately (`systemprompt_test.go:29–119`, `internal/instructions/default_prompt_test.go:15–44`). A separate offline check rendered four-line Unicode and ASCII trees unchanged through both streaming and final Markdown at 24, 40 and 80 columns. These tests establish what reaches the model and what the terminal renderer preserves.

## Which template changed

At `viktordanov/uah@1eafeb98`, openai-codex prefers `gpt-6.3-astra`, then `gpt-6.1-sol` if listed by the provider, otherwise `gpt-6-sol` (`internal/app/catalog_defaults.go:9–11`, `defaultmodel.go:15–37`). The 6.1 default in `internal/instructions/codex.go:8–14` is historical. The 19,729-byte default applies even to models absent from the bundle. Model selection and prompt selection are separate (`internal/engine/embedded/wiring.go:546–555`).

Compared `openai/codex` at [rust-v0.179.0](https://github.com/openai/codex/blob/def35dcf1e9d26e96d542cbe87d9db15d088cb6b/codex-rs/models-manager/models.json#L4) and [main on 2026-12-21](https://github.com/openai/codex/blob/6d5485746bb95778e985fd7045971805cf0fa73e/codex-rs/models-manager/models.json#L4). Their `codex-rs/models-manager/models.json` files match byte for byte. All 14 base templates from [rust-v0.177.1](https://github.com/openai/codex/blob/68bee04c62461278e97c4b88a9b04770aaa8539b/codex-rs/models-manager/models.json#L4-L1986) still match by slug. Only 6.3 Astra was added. UAH's `gpt-reserve` has no corresponding row (`internal/models/bundled.json:241`).

| Codex base | UTF-8 bytes | What differs |
| --- | ---: | --- |
| [6.1 Sol, rust-v0.159.1](https://github.com/openai/codex/blob/8e68a98ef03cdde76d2e6800791ebdf1b3b95b24/codex-rs/models-manager/models.json#L251) → [current](https://github.com/openai/codex/blob/def35dcf1e9d26e96d542cbe87d9db15d088cb6b/codex-rs/models-manager/models.json#L773) | 21,779 → 21,534 | The original equals `internal/instructions/codex_prompt.md`. Changes start at decoded line 150. Hunk 9 replaces this entire skill and plugin section (`default_prompt.diff:53`). |
| [6.2 Sol](https://github.com/openai/codex/blob/def35dcf1e9d26e96d542cbe87d9db15d088cb6b/codex-rs/models-manager/models.json#L256) and [6.2 Astra](https://github.com/openai/codex/blob/def35dcf1e9d26e96d542cbe87d9db15d088cb6b/codex-rs/models-manager/models.json#L436) | 25,959 each | Identical bases include caller compatibility, retries, frontend fonts, Mermaid and interactive visuals. Separate approval fields differ ([Sol](https://github.com/openai/codex/blob/def35dcf1e9d26e96d542cbe87d9db15d088cb6b/codex-rs/models-manager/models.json#L261), [Astra](https://github.com/openai/codex/blob/def35dcf1e9d26e96d542cbe87d9db15d088cb6b/codex-rs/models-manager/models.json#L441)). |
| [6.3 Astra](https://github.com/openai/codex/blob/def35dcf1e9d26e96d542cbe87d9db15d088cb6b/codex-rs/models-manager/models.json#L85) | 18,161 | Emphasizes recovery, quiet waits and reporting flaws and assumptions. Keeps interactive visuals, drops Mermaid and the detailed coding and file-link rules. |
| [6 Sol fallback](https://github.com/openai/codex/blob/def35dcf1e9d26e96d542cbe87d9db15d088cb6b/codex-rs/models-manager/models.json#L1123) | 18,754 | Also assumes Mermaid, asynchronous questions and Codex's code execution tools. |

## What UAH adds at runtime

- **System message.** `viktordanov/uah-core@v0.16.0` prepends its asynchronous tool guidance and optional skill list (`harness/contextbuilder/builder.go:34–40,88–93`, `skills.go:21–44`, `prompts/preamble.md:1–7`). UAH supplies the default or `model_instructions_file`, then project instructions and environment (`internal/app/setup.go:137–149`, `internal/instructions/instructions.go:255–279`). Children can append role text. Review uses a separate prompt (`internal/agents/manager.go:332–334`, `review.go:30`).
- **Developer messages.** Prepared context can update scoped rules and permissions. An enabled `$skill` mention puts the skill body before the user message (`internal/engine/embedded/prepare.go:65–66,96–105`, `snapshot.go:40–45`, `mentions.go:31–75`). The 6.3 persistence and budget fields match [Codex](https://github.com/openai/codex/blob/def35dcf1e9d26e96d542cbe87d9db15d088cb6b/codex-rs/models-manager/models.json#L87-L128) before UAH adapts unsupported tools. They apply separately in persistent mode (`internal/models/bundled.json:79–87`, `internal/models/codex.go:58–61,90–94`, `internal/persistent/adapt.go:14–29`, `internal/session/persistent.go:190–212`).
- **Tools.** Keep UAH identity, parallel calls, Bash quoting, `$UAH_HOME`, local `SkillUse` and conditional MCP discovery (`internal/instructions/default_prompt.md:1,119–126,152`). Use blocking `request_user_input` only when offered and otherwise ask in the final answer. Headless runs can retain the conditional wording while the tool is absent. Codex async questions, `ALL_TOOLS` and orchestrator lookups would misdirect calls (`internal/app/setup.go:183,436–441`, `internal/engine/embedded/tools.go:76–102,457–463`, `mcpsearch.go:38–57`, `questiontool.go:111–120,142–155`).

## Where a refresh would conflict

The [offline checker](../../../tools/upstreamreview/README.md#check-a-new-release) verified all eight inputs per revision for both the committed pair and a temporary rust-v0.179.0 candidate. Both comparisons returned the expected exit 1. The checks found two conflicts that need human review before adopting upstream changes.

- **Prompt.** The one overlapping edit is in the replaced skills and plugins section. Keep UAH’s local discovery, permissions and tool names. The review rubric, patch grammar and patch declaration match across both comparisons.
- **Models.** The newer snapshot adds fields the comparator does not yet track and disagrees on the 6.2 Sol service tiers and 6.3 Astra default effort. The bundled medium setting follows the [recorded login response](../../design/gpt-6-3.md), while the public file says low. Leave catalog policy separate. From 0.177.1 to 0.179.0 only the catalog and [shell declaration](https://github.com/openai/codex/blob/def35dcf1e9d26e96d542cbe87d9db15d088cb6b/codex-rs/core/src/tools/handlers/shell_spec.rs) changed among these eight files. The wire tests for questions, Bash and patches passed.

## What to test separately

1. **First try 6.3's quiet waits and final disclosures.** UAH asks for updates within a minute and discourages longer waits (`internal/instructions/default_prompt.md:79,124`). Its own delegation guidance favors a single wait across remaining IDs, with a default of one hour (`internal/agents/prompt.go:40–45`, `internal/engine/wait.go:5–10`). Test an explicit exception for unchanged waits alongside the [handoff cases](../202-agent-delegation/research.md#experiments-in-priority-order). Count repetitive updates during a long wait and check whether the final names a failed check or an assumption. Keep progress on meaningful changes.
2. **Try one 6.2 coding rule.** Check existing callers and retry behavior on a partial failure. Score the resulting state and unrelated edits. Leave frontend preferences to relevant skills. Skip a wholesale rebase or model fork until a controlled comparison shows a gain.
3. **Separate owner choice.** UAH allows an explicitly invoked skill or plugin to direct external messages (`internal/instructions/default_prompt.md:11`). Both newer families require explicit authorization. Prefer explicit user authorization and test a draft-only request with a simulated sending tool before any policy change.

## Reproduce

Run the first command in each pinned Codex checkout and the second in UAH. For exact comparisons, select by slug and extract the template with `jq -jr` to avoid adding a newline.

```sh
rtk proxy jq -r '.models[] | [.slug, (.model_messages.instructions_template | utf8bytelength)] | @tsv' codex-rs/models-manager/models.json
rtk proxy git show 1eafeb98:internal/instructions/default_prompt.md | rtk proxy wc -c
```

Run `go test -race -count=1 ./internal/instructions ./internal/app ./tools/upstreamreview` at `1eaffb56`. For the newer candidate, make the [temporary manifest](../../../tools/upstreamreview/README.md#check-a-new-release) with the pinned 0.179.0 commit above. Its model file has SHA-256 `46a084eb29fd60c0c70794695f30cf0a427f02622e5c5888001bd010de64d8cb`.

Live overrides, model compliance, fonts, token cost and response latency remain untested. No upstream template or model setting was adopted. Run a separately approved [P7 comparison](../../../tools/agentbench/README.md) before adopting broader behavior changes.
