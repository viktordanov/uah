<!-- memoria:section id="overview" files="compaction.go" -->
# Compaction

<!-- memoria:export id="summary" -->
uah compacts a long conversation as Codex does: the earlier user messages stay verbatim, and the rest is replaced by a model-written handoff summary, or on OpenAI providers by the provider's encrypted compaction item. uah adds a state ledger read from the tool calls, keeps the last tool calls verbatim, first replaces old tool outputs with stubs when that frees enough, and measures every compaction, with an offline evaluation over recorded sessions.
<!-- /memoria:export -->

This package holds everything about compaction that does not depend on the engine: the strategy that makes each record (`Strategy`, `Automatic`), the request rewrite, the state ledger and the facts it lists, elision, the summary call over any runner `llm.Adapter`, the token estimates, the context window lookup, the compaction log, and the stats. The embedded engine (`internal/engine/embedded/compact.go` and the files next to it) decides when to compact, gives the strategy the summary call and the provider's remote compaction, saves the record, and emits the events. `eval` and `evalrun` below it measure strategies offline. The facts about Codex were checked against Codex `rust-v0.156.1` (local compaction) and `rust-v0.159.1` (remote compaction), and the facts about the runner against unreal-agent v0.1.1. The [design record](../../docs/design/compaction.md) has the measurements behind the defaults.

1. [The request rewrite](#the-request-rewrite)
2. [The strategy](#the-strategy)
3. [What a summary keeps](#what-a-summary-keeps)
4. [The summary call](#the-summary-call)
5. [Remote compaction](#remote-compaction)
6. [Persistence and resume](#persistence-and-resume)
7. [Triggers](#triggers)
8. [Measuring compaction](#measuring-compaction)
9. [The context meter](#the-context-meter)
10. [Failures](#failures)
11. [Settings](#settings)
12. [Extension points](#extension-points)
<!-- /memoria:section -->

<!-- memoria:section id="rewrite" files="compaction.go keep.go elide.go" -->
## The request rewrite

The runner's context builder produces every model request: the system message, then the history in order. The builder is append-only after each turn, so the first items of a request stay the same on every later request and after a resume, where only their tool outputs may be rendered differently (see [Persistence and resume](#persistence-and-resume)). A compaction `Record` covers the first `Covered` items after the system message. It covers everything except the user messages at the end of the request, because they are new input and follow the summary, as in Codex, and, for a summary, the last tool calls it keeps (`CoverableKeeping`, five by default).

`Apply` rewrites a request with a record:

1. The system message, unchanged. It can change between requests (instructions, skills) without breaking the record.
2. uah's own context among the covered developer messages, whole (`Developer`): the session's first [prepared context](../contextprep/README.md) and a fork's last note on its `$TMPDIR` (`ForkNotePrefix`), one of each, as Codex keeps its initial context. Then the [persistent mode](../../docs/design/persistent-mode.md)'s state (`persistent.Kept`): its instructions while they are in force, and the last budget with the last deadline, as Codex renders its full world state into the new context. They are kept whatever the record's floor. Every other developer message (a subagent's or a background shell's end, a skill a `$mention` loaded, a review's note) is left to the summary: kept whole, they piled up over a long run until a compaction freed nothing and the session compacted after every command. The ledger names a skill a `$mention` loaded, as one `SkillUse` loaded. The covered configuration updates, the items that set the effort with [effort updates](../engine/README.md#adaptive-effort), are dropped; `Configured` gives the effort they last set, which the requests after the compaction carry instead. So is a [goal](../goal/README.md)'s steering sent as a developer message (the budget limit, an edited objective).
3. The user messages among the covered items that `Kept` keeps: the newest ones up to the record's cap (`Record.Keep`). By default that is Codex's 20,000 tokens (`UserMessageMaxTokens`, Codex's `COMPACT_USER_MESSAGE_MAX_TOKENS`), at most a quarter of the window (`Settings.KeepFor`), so a small model's compacted context is not mostly old messages. The record saves the cap it was made with, so what the model sees does not change when the setting does. The message that crosses the cap is shortened in the middle with Codex's marker, "…N tokens truncated…". Older messages are left to the summary. The runner's heartbeat messages ("Heartbeat: waited …") are not the user's, so they are left to the summary too, and so are a [goal](../goal/README.md)'s continuation messages. The user's goal records (`/goal` set, edit, pause, resume, clear) stay whole, whatever the cap, in their order, as Codex keeps them. A record with `Pin` set (the [hybrid strategy](#the-hybrid-strategy)'s) keeps them with `Pinned` instead: every message when they fit the cap; else the oldest whole messages up to half of it, the first always, and the newest whole messages in the rest, the latest always, with one note where the middle was left out. Only a first or latest message that alone is over its share is shortened.
4. The summary message: a user message with Codex's `summary_prefix.md`, a newline, the summary, and the state ledger (`Record.Ledger`). A remote compaction has a placeholder message instead, which the engine's transport replaces with the provider's item, then the ledger as its own message.
5. The items after the covered ones, unchanged, except three kinds. The output of a call the record elided (`Record.Elided`) is a stub. A call the record deleted (`Record.Deleted`) is left out with its output, and a response whose every call it deleted is left out whole (`Delete`). A tool result whose call was covered becomes a user message ("Output of the earlier tool call …"), so the provider never sees an output without its call; an image in it is named, not sent.

A record that covers nothing and elides outputs (an elision pass before any summary) only stubs or deletes those outputs.

An example, with fewer calls than a summary keeps, so it covers them all. The request at the time of `/compact`:

```text
system
developer  "<context_preparation>…"              covered
user       "fix the build"                        covered
tool call  c1 Bash {"command":"go build ./..."}   covered
tool result c1 "main.go:3: undefined: x"          covered
assistant  "I fixed main.go."                     covered
user       "also run the tests"                   new input
```

The request after it, and every later one, starts like this:

```text
system
developer  "<context_preparation>…"
user       "fix the build"
user       "<summary prefix>\n<summary>\n\n<uah_state_ledger>…"
user       "also run the tests"
...        (the items that follow)
```

A second compaction covers more items and replaces the first summary. Its summary call sees the first summary, so nothing is lost; the user messages still come from the covered items, so they stay verbatim.
<!-- /memoria:section -->

<!-- memoria:section id="strategy" files="strategy.go automatic.go" -->
## The strategy

A `Strategy` decides what a compaction does. `Compact` takes a `Request` (the history, the latest record, the trigger, the `/compact` focus, the context in use, and the start time) and an `Env` (the window, the automatic limit, the `Settings`, the current model, a `Summarizer`, an optional `RemoteCompactor`, and a logger). It returns the next record, with its stats. It does not save the record, and it does not decide when to compact: the engine does both. `Request.Latest` is nil when there is no record, or when the saved one no longer matches the history.

`Automatic` is the default, and it is what uah does today:

1. A `/clear` (`TriggerClear`) drops everything, with no model call (`NewClear`).
2. An automatic compaction first tries elision on top of the latest record, in the shape `Elision.ShapeFor` gives for `Env.Model`. It keeps the result when it brings the context to three quarters of the automatic limit or less.
3. When `Env.Remote` is set and the `/compact` has no focus, it asks the provider for its remote compaction. A failure, other than a cancel or nothing to compact, is logged, and the local summary runs.
4. Else it writes a local summary of all but the last tool calls, with the state ledger.

`ErrNothingToCompact` means the history has nothing a compaction could cover yet. The engine's compactor and `evalrun`'s "uah automatic (stub)" and "uah automatic (delete)" run the same `Automatic` code, with each elision shape.
<!-- /memoria:section -->

<!-- memoria:section id="hybrid" files="hybrid.go hybridstate.go keep.go prompts/hybrid.md" -->
## The hybrid strategy

`Hybrid` is a second `Strategy`, ledger item 164's S4, after the [research](../../docs/design/compaction-quality/research.md) (strategies 2 to 4, Q3). It answers two faults of `Automatic`: the summary call reads the view, so each summary is a summary of the previous one, and the user messages are kept newest first, so the original task is the first to go. No setting selects it yet; `evalrun` measures it. Each compaction makes its record in one batch, and it never elides, since on gpt-6.2 an edit before a reasoning item drops every later one:

1. **Pinned user words.** The record sets `Pin` (`PinMaxTokens`, 30,000, at most an eighth of the window), so `Apply` keeps the covered user messages with `Pinned`, the oldest protected.
2. **A summary log from the raw history.** `Record.Log` holds one `LogEntry` per stretch of raw covered items (`From`, `To`, and the summary). A compaction summarizes only the raw items since the log's end with `Env.Summarize`, and appends the result. `HybridPrompt` (`prompts/hybrid.md`, uah's sections for one stretch) is the prompt written for these calls; the summarizer brings its own prompt, so `evalrun` sets it, and the engine would have to. A stretch whose request is over seven eighths of the window is split at the starts of model responses and user turns, one entry each. A summary is never summarized: when the rendered log is over `LogMaxTokens` (12,000), the older half of the entries is summarized again from its raw items, with each tool output over 1,000 bytes as a stub, and stops when that would not make fewer entries. A latest record with no log (another strategy's, or a `/clear`) starts the log again at its floor. `RenderLog` is `Record.Summary`: one entry alone, or each in a `<summary_part>`, oldest first, with a note that only the latest part's state and next step are current.
3. **The state from all the raw covered items.** `HybridState`, in `Record.Ledger`, is read by rules from every covered item above the floor each time, so no fact depends on the previous summary: the changed files, like `git status` (`apply_patch`'s, and what Bash commands wrote when `Hybrid.ShellChanged` is set), the attempts (`Attempts`: each command that failed, its runs folded, its exit and last error line, the ones still failing before the ones that passed later), the files read, the skills, the open subagents, the focus, and the bodies of the skills used, loaded again (`LoadedSkills`; `ReloadSkillTokens` each, `ReloadSkillsTokens` in all, at most a tenth of the window). Each list keeps its newest entries in its byte budget.
4. **The recent tail.** The last `KeepCalls` tool calls (`DefaultKeepCalls`) stay verbatim after it, as `Automatic`'s summary leaves them.

A `/clear` drops everything, as in `Automatic`. The stats name `StrategyHybrid`, and `Stats.Call` sums the calls.
<!-- /memoria:section -->

<!-- memoria:section id="keeps" files="ledger.go facts.go elide.go compaction.go models.go" -->
## What a summary keeps

- **The state ledger.** `ExtractFacts` reads covered tool calls by rules, with no model: the files `apply_patch` changed with their added and removed lines (patches that applied only), the Bash commands whose last run failed (the runner's `Exit code: N` line) with the end of their stderr, the paths the commands named (`PathsIn`, the research's rule) and the images viewed, the skills loaded, and the subagents spawned and not closed. `Ledger` writes them, and the `/compact` focus, in a `<uah_state_ledger>` block in a fixed format: paths grouped by directory, each list keeping its newest entries within a byte budget and counting the rest, at most `LedgerMaxTokens` (8,000; 850 before item 164). `LedgerWithin` scales each budget to another cap, which `Settings.LedgerTokens` sets for `Automatic`; at a tiny cap a budget under the three bytes of the `…` marker leaves each entry as the marker alone. On the longest session, the old 850-token cap was why the ledger lost the older failing commands and changed files after a few rounds; at 4,000 and above it kept them all through six compactions (item 164). The compactor builds it from the covered items above a `/clear`'s floor, so it lists the whole session, not only what came after the previous summary.
- **Elision.** `Elision.Elidable` picks the outputs to stub: those with `AfterCalls` calls after them, and those over `BigTokens` with `BigAfterCalls` after them (`DefaultElision`: ten, and 2,000 tokens after three), never a SkillUse body or the advisor's advice, and never an output under 100 tokens. `Stub` names the tool, the command or path, the exit code, and the size. `Record.WithElided` adds them to a record, which keeps the summary it had; `StillElided` is what a new summary keeps of them.
- **The elision shape.** `Elision.Shape` says how an old output is hidden. `ShapeStub`, the zero value and uah's default, replaces the output with its stub and keeps the call. `ShapeDelete` deletes whole model responses: `Elision.Deletable` applies the rules to each response (the age of its newest call, the size of all its outputs) and picks all of its calls or none, and `Record.WithHidden` adds them to `Record.Deleted`. A response with a SkillUse or advisor call, a call still running, or a call already hidden stays. When every call of a response is deleted, `Delete` leaves out the whole response: its calls and outputs, its reasoning, and its messages. A record from before that rule may hold part of a response; `Delete` then leaves out those calls, and the response's reasoning only when nothing else of it stays, because the provider takes a reasoning item only before the item it led to. The rule looks only at each response's own items, so the requests after a pass share their prefix and the prompt cache holds. `ShapeAuto` is `ShapeStub` on every model. On gpt-6.2-astra, a stub in place makes the server remove every later reasoning item (experiment E1 in the [compaction strategies](../../docs/design/compaction-strategies.md#results)). E1 kept the reasoning after deleting pairs, but in live sessions deleting part of a response and then deleting whole responses both removed every later reasoning item ([B1's live test](../../docs/design/compaction-quality/b1-live.md)). So where `EditsInPlaceSafe` is false, a deletion loses the reasoning as a stub does and only hides more, and where it is true, a stub keeps it. Which shape keeps quality better is not decided yet, so the default stays `ShapeStub` on every model; `UAH_ELIDE_SHAPE` (`stub`, `delete`, `auto`) picks another for an A/B run.
- **The model seam.** `models.go` holds the facts about models that compaction uses: `EditsInPlaceSafe` (false for gpt-6.2 and later, where any change to earlier history loses the reasoning) and `ReasoningBytesPerToken` (see [Triggers](#triggers)). Item 165, the model profile, replaces these functions; nothing else changes.
- **The last calls.** `CoverableKeeping` is `Coverable` leaving the last tool calls and the model output around them after the summary: the covered range ends where the model response that made the chosen call starts, so no call is split from its output. `NewRecordCovering` makes a record over such a range.
<!-- /memoria:section -->

<!-- memoria:section id="summary-call" files="summary.go prompts/prompt.md prompts/sections.md prompts/summary_prefix.md" -->
## The summary call

`SummaryRequest` builds the call from the history as the model sees it (with the latest compaction applied): the system text becomes the call's instructions, then the history, then the prompt as a user message. The prompt (`Prompt`, `prompts/sections.md`) is Codex's opening with fixed sections: Goal, Constraints, Decisions, State, Errors, TODOs, and Next. On the owner's sessions it kept more failing commands, errors, and paths than Codex's own prompt (`CodexPrompt`, `prompts/prompt.md`), in shorter summaries. `compact_prompt` or `experimental_compact_prompt_file` replaces it (`Settings.SummaryPrompt`). `uah prompts init` writes `prompt.md` to `~/.uah/prompts/compact.md` as a starting point for the file. A `/compact <focus>` adds "The user asked this summary to focus on:" and the focus, as Claude Code's `/compact [instructions]`; the record keeps the focus. `Summarize` sends the call through `internal/llmcall` with no tools and returns the text with the call's usage (`Summary`), the summary model (`compact_model`, else the session's current one, as Codex) and effort (`compact_effort`, else the session's), the session as the prompt cache key, and no deadline (`llmcall.Request.NoDeadline`): a summary of a long history at a high effort can take more than llmcall's 5 minutes, and the engine's transport retries a stream that sends no data for `stream_idle_timeout_ms`. A summary model other than the session's is trimmed to its own window.

The history can be larger than the window, for example when one tool output filled it. `Summarize` first replaces the newest tool outputs with stubs (`ElideToFit`, newest first, each output keeping its call), so the summary model still sees the conversation's shape. When every output is a stub and it still does not fit, it drops the oldest items until the estimate fits the window next to the prompt and the instructions, as Codex drops the oldest history when a summary call overflows. When the provider still reports an overflow (`llmcall.ErrContextWindow`), it retries with three quarters of what it sent, at most four times. A tool result whose call was dropped becomes a user message, as in the rewrite.

`prompt.md` and `summary_prefix.md` are Codex's, under the Apache License 2.0 (`prompts/LICENSE-codex`); `sections.md` is uah's, after Codex's.
<!-- /memoria:section -->

<!-- memoria:section id="remote" files="compaction.go settings.go" -->
## Remote compaction

Codex `rust-v0.159.1` compacts on its OpenAI providers by sending the turn's request with a `{"type":"compaction_trigger"}` input item after the history; the provider answers with one `{"type":"compaction","encrypted_content":...}` item, which later requests send after the kept user messages in place of the history. The runner's `llm.Item` (v0.1.1) has neither item, so the engine's transport carries them (`internal/engine/embedded/remotecompact.go`). `Automatic` makes the record: it applies the latest record, stubs the newest tool outputs when the history is over 95% of the window (`ElideToFit`), and sends that view through `Env.Remote`, the engine's `RemoteCompactor`. This package holds the record's side: `Record.Remote` is the item as the provider sent it, `RemotePlaceholder` is the message `Apply` puts where it goes, `RemoteMarker` finds that message in a request body, and `Settings.RemoteKeepFor` is Codex's 64,000-token cap on kept user messages (`RemoteKeepTokens`), at most a quarter of the window. The item cannot be read, so the ledger follows it as its own message.
<!-- /memoria:section -->

<!-- memoria:section id="persistence" files="log.go compaction.go rewind.go" -->
## Persistence and resume

A compaction is one JSON line in `sessions/<id>.compaction.jsonl`, next to the runner's session file: the number of covered items, two SHA-256 fingerprints of them (`Shape` and `Hash`), the summary, the ledger, the remote item, the elided calls and the deleted calls, the trigger, the model, the time, and the stats. The last readable line applies. An elision pass writes a line too: the record before it with more elided or deleted calls. `Log.Append` syncs the file, and it ends a line that a crash cut short before it writes, so the new line stays readable.

A [validated checkpoint](../engine/README.md#resuming-a-compacted-session) supplies the projected prefix on resume. `ProjectTail` applies the same elision, deletion and orphaned-result rules as `Apply` to everything after it. Another summary reloads the covered items to keep their original numbering. A clear honors a matching summary boundary even if a projected child has no model output before its new input.

On a checkpoint miss a resumed run replays the session file into a fresh builder, which produces the same covered items, so the record applies again. The runner renders each tool output again from its operation, though, with the tools of the version and configuration that resume: a new output format, or a sandbox hint, can change an output while the history stays the same. So `Apply` checks the record's `Shape`, a hash of the covered items with each tool result by its call alone. `Hash`, of the items with their outputs, is checked only for a record written before `Shape`, and still written for the versions before it. When the history does not match (the session file was changed outside uah), the engine reports the mismatch once and estimates the full history, since the last response measured the compacted one: over the automatic limit, it compacts again from scratch; under it, the full history goes out. A line that does not decode is skipped and logged, so one bad line does not stop a session from resuming.

The log is also the source for a reloaded transcript: `session.Load` adds each record as an `engine.Compacted` event to the run it happened in. The runner's `events.jsonl` stays as the runner wrote it.

Going back to an earlier message writes a `Rewind` to its own log, `sessions/<id>.rewind.jsonl` (`RewindLog`): the message, the first and last runner item sequences it cuts, the time, and the context the last response before the cut reported. `Cuts.Hides` tells the embedded engine's store which items to leave out, so the context builder rebuilds the history without them. Because the builder then produces different items after the cut, a compaction made before a rewind that covered the cut message no longer matches; `Cuts.After` lets the engine skip it silently and apply the one before it. `session.Load` adds each rewind as an `engine.Rewound` event. See the [rewind design](../../docs/design/rewind.md).
<!-- /memoria:section -->

<!-- memoria:section id="triggers" files="estimate.go window.go models.go" -->
## Triggers

- **Manual.** `/compact` compacts before the live run's next model request, or before the first request of the next run when the session is idle.
- **Clear.** `/clear` records a compaction with the `clear` trigger and no summary (`NewClear`): every item so far is dropped from what the model sees, with no model call, and the session and its file stay the same. Its `Floor` is its `Covered`; `Apply` leaves the items below a record's floor out entirely, and a later compaction carries the floor forward, so a summary after a clear keeps only the user messages after it. Codex and Claude Code start a new session for `/clear`; uah stays in the session, and `/new` starts a new one.
- **Automatic.** Before each model request, when the context in use reaches the automatic limit (`Settings.Limit`) and there is something new to cover. The strategy decides what to do (see [The strategy](#the-strategy)). `Automatic` first tries elision; the summary runs when the stubs leave the context above three quarters of the limit. The limit is `auto_compact_percent` of the window (`AutoLimit`; 90 by default, as Codex), lowered to `model_auto_compact_token_limit` when that is smaller, as Codex takes the lower of its token limit and 90% of the window. The second condition stops a history that stays large after a compaction from compacting on every request. An automatic compaction that leaves the context at 95% of the limit or more (the system prompt and the kept messages alone fill it) reports a warning and stops automatic compaction for the run, since another summary cannot shrink what stays. That check is an estimate, which cannot see a remote compaction's item, so the first response after an automatic compaction checks again with the tokens it reports: at 95% of the limit or more, automatic compaction stops for the run too (`engine.AutoCompactionStopped`, `auto_compaction_stopped` in `uah exec --json`).

The context in use is Codex's measure (`InUse`, after `get_total_token_usage`): the last response's total tokens plus an estimate of the items added after the last item the model produced, such as tool outputs and new messages. When the last response reported no usage (a provider without usage, or the first request after a compaction), the whole request is estimated. The estimate is Codex's (`EstimateTokens`): the model-visible bytes divided by four, 7,373 bytes for an image, and three quarters of the encoded length less 650 for encrypted reasoning. That last part is several times too high: the provider counts about one input token for each reasoning token the item took to make (1.01 at the median, from the usage's per-item attribution on the owner's sessions, on gpt-6-astra and gpt-6.2-astra), and Codex's estimate is 1.4 to 5 times that. So the engine and the strategy (its stats, the kept calls, and the remote compaction's fit) estimate with an `Estimator`, which is Codex's estimate except for a reasoning item. The summary call's trim (`SummaryCall.Estimate`) uses it too. A reasoning item counts the reasoning tokens that its response reported (`Reasoned`, by item ID; a response's tokens are shared among its reasoning items by their encrypted length). The engine reads them from the session's responses when the run starts and adds each new response. An item without them counts its encrypted length divided by `ReasoningBytesPerToken` for the model (32 on gpt-6.2 and later), or Codex's estimate on a model without a ratio. Codex's estimate also leaves out the tool definitions, which the provider counts in every request: 6,300 to 8,600 tokens for uah's own tools on the owner's sessions, and 24,000 to 27,000 with MCP servers. An estimate of a whole request (`Estimator.Request`, and `InUse` when it estimates the whole request) adds `Estimator.Tools`. The engine sets it to what the last response reported for the same tool definitions (`ReportedToolTokens`: the usage's `attribution.request_fields.tools`, which openai-codex sends), and otherwise to the definitions' JSON bytes divided by four (`ToolTokens`). That fallback is low for hosted tools such as web search, whose instructions the provider adds, and no offline data could calibrate it; a request to the provider with uah's tools would.

On the six sessions of the [compaction strategies](../../docs/design/compaction-strategies.md), with E0's cuts, the median estimate against the reported input went as follows (Codex's estimate, then with the reasoning tokens, then with the tools too):

| Session | Model | Codex | Reasoning | Tools too |
| --- | --- | --- | --- | --- |
| `04f2d8c1` | gpt-6-astra | 0.92 | 0.89 | 0.89 (no reported tools before the cuts) |
| `0653d740` | gpt-6-astra | 0.77 | 0.72 | 0.79 (0.95 on the cuts with reported tools) |
| `1d236cfb` | gpt-6-astra | 0.97 | 0.87 | 0.88 (no reported tools before the cuts) |
| `b2d7ba3e` | gpt-6.2-astra | 1.42 | 0.82 | 0.90 |
| `c28a8447` | gpt-6-astra | 0.95 | 0.88 | 0.94 |
| `ddafa339` | gpt-6-astra | 0.80 | 0.78 | 0.93 |

Without reported tool tokens, the measure uses the capture's tools, which are not the session's, so those two rows do not measure the fallback.

The model facts the estimate and elision depend on, the bytes of encrypted reasoning per token (`ReasoningBytesPerToken`) and whether earlier history may change without losing the reasoning (`EditsInPlaceSafe`), come from the model profile (`models.ProfileFor`, `internal/models/profiles.go`): a change to a model's behavior is one row there.

The window comes from `ContextWindow`, the one function every caller uses: `model_context_window` when set, else the value of the model catalog the caller passes as a `WindowLookup` (the session's `models.Manager.Window`: the provider's list, cached, or Codex's bundled catalog), else 272,000 tokens. The package reads no global catalog.

The engine runs a compaction as a job under the run, not under the request. The runner cancels a model request when a message arrives; the next request then waits for the same job instead of starting a second summary. An interrupt cancels the job, and the request that waited does not go out.
<!-- /memoria:section -->

<!-- memoria:section id="measuring" files="stats.go eval/eval.go eval/facts.go eval/report.go evalrun/cut.go evalrun/capture.go evalrun/strategies.go evalrun/summaries.go evalrun/run.go evalrun/chain.go evalrun/chainstrategies.go evalrun/chainreport.go evalrun/estimate.go evalrun/probe.go evalrun/probecut.go evalrun/proberun.go evalrun/proberef.go evalrun/probejudge.go evalrun/probestages.go evalrun/probereport.go evalrun/probev1.go evalrun/probechains.go evalrun/probedelete.go evalrun/probehybrid.go evalrun/probeclaude.go" -->
## Measuring compaction

Every record carries `Stats`: the `Strategy`, a `Method` (local, remote, elide, clear), the `Phase` (pre-turn or mid-turn, `PhaseOf`), the tokens in use before and the estimate after, the summary's and the ledger's tokens, the stubbed outputs, the summary call's `Usage`, and the duration. `Stats.Line` is the one-line form `uah exec` and `uah sessions show` print, and `Stats.Attrs` the engine's log line.

`eval` measures a strategy's rewrite of one request, with no I/O: `Measure` compares the request after with the `Case`'s request before, for tokens per `Actor`, headroom, the tokens after the prefix both share (the first request's cache miss), the recall of each fact `Kind` outside the system message (`ExtractFacts` of the covered items), the user messages and SkillUse bodies kept, whether the first user message is still there whole (`FirstUser`), and `Refetch`: among the next 20 Bash calls the session made, those that name a path or repeat a command whose output is gone. Its token counts use the `Case`'s `Estimate`, the zero value being Codex's estimate. `Summarize` aggregates a strategy's results and `Write` prints Markdown tables of numbers only.

`evalrun` runs it on recorded sessions. `Points` picks the cuts: the session's recorded compactions and the requests that first reached `Thresholds` (50k to 200k input tokens). `Cut` copies the session file up to an item, with every `ProcessGroupID` zeroed, since uagent kills the process groups a session file records as live when a run starts. It then appends a canceled `operation` line for each operation not yet ended at the cut, so opening the copy never runs a command again in the session's workspace; the items keep their sequences, which `Points` and the rewinds name. `Capture` opens the copy on the embedded engine in a scratch home, with the session's rewinds made by then, a client that records the first request and ends the run, and subagent tool names known but not offered, and returns that request (`CaptureRequest` also returns its tools). It runs on a bundled model that takes effort updates, offline, so the history's configuration updates stay in the request as the compactor sees them. That model and its tools are not the session's, so every estimate in `evalrun` is the engine's for the session (`estimate.go`): the model from the session's sidecar, the reasoning tokens its responses reported, and the tool tokens the last response before the point reported, else the captured tools' estimate. The cuts, the strategies, the chained replay's timing and its measures all use it. `Strategies` are the strategies it compares, built from this package's functions; "uah automatic (stub)" and "uah automatic (delete)" run `Automatic` with each elision shape, as if the request had just reached the limit; `Summaries` supplies summaries from the session's compaction log, a cache, a model (`Live`, only when asked), or `StubSummary`. `Run` reports the aggregates and how many recorded compactions the capture reproduced: each record applies to its own cut's request at the record's `Covered` (by `Shape`, as `Apply` checks; a compaction that kept the last calls covers fewer than `Coverable`), and how many of those have the same tool outputs (`Hash`). The hidden `uah compaction eval` prints them.

Those cuts measure only a session's first compaction. The chained replay (`RunChain`, `uah compaction eval --chain`) measures the rounds after it. It captures each session's whole history once, with a longer time limit (`CaptureWithin`). It walks the points where the session sent a model request: before each run of items the model produced. At each point, the strategy's latest record rewrites the history so far. The replay keeps the estimate running, from the request after the latest compaction (its tools included) plus the raw items added since, so it applies a record only when it compacts. After a real remote compaction the request holds a short placeholder, so the estimate prices the provider's item instead, at the call's output tokens (`RemoteItemExtra`, as the record's `Stats.After` does), and keeps pricing it so through an elision pass on top, which carries the item with stats of its own. The strategies replay a session in parallel, at most `ChainOptions.Concurrency` at once (the probe plan's `concurrency` in the prepare stage). When the estimate reaches the automatic limit (90% of the window) and there is something new to cover, the strategy compacts. A compaction that leaves the context at or above the limit is stuck, and the replay compacts again only after the next user message, as the engine stops for the run. The strategies are `Compactor`s, a small interface: from the history and the latest record, the next record and the summary call's input. `ChainStrategies` are Codex's summary, the summary with the ledger, uah's automatic compaction as `compactrun.go` does it with each elision shape ("uah automatic (stub)" and "uah automatic (delete)"), and with stubs and its ledger capped at 2k, 4k and 8k tokens ("uah automatic (ledger 2k)" and the others), Codex's remote shape, masking (every tool output older than the last 3, 5 or 10 calls a stub, every call and reasoning item kept, a summary when that does not get under the limit), and the probes' S4 and S5. A summary reads the view, with the previous summary in it, as uah's call does; the cache key is the hash of that view. Offline, a stub stands in, with the hash's start so that each round's stub differs. A strategy with its own prompt (S4 and S5) gets its summaries with that prompt, cached under it (`ChainOptions.Prompted`), from the command line too. `--max-case-tokens` bounds only the cuts' summary calls, so the command refuses it with `--chain`. For each round, `Round` holds the floor, the raw history added before the next compaction, the summary call's input, the first request's tokens past the prefix it shares with the request before (`eval.CacheMiss`), and `eval.Measure`'s facts for the first `ChainRounds` rounds, with the raw history as the request before. `WriteChain` prints each strategy's totals and rate (compactions per million raw tokens), each round's medians over the sessions that reached it, and each session's compactions.

`ChainOptions.MaxRounds` stops each chain after that number of compactions. Thus a live run pays only for the rounds that it uses. Each `Round` keeps its `Point` and its `Record`. The point is the index of the request where the strategy compacted.

`RemoteChained` ("codex remote (real)") makes a real remote compaction. It runs `Automatic` with the remote compaction of the provider (`ChainOptions.Remote`) and with no local summary. If the call fails, the replay stops. `embedded.LabRemote` sends this call outside a session, with the client, the switcher, and the transport of a session.

### Probes with real calls

A probe is a question to the model after a compaction. A judge model gives a score to each answer. This is ledger item 164, and its [test tree](../../docs/design/compaction-quality/test-tree.md) gives the method. The hidden command `uah compaction probe <plan.json>` runs it. The command reads only the session copies in `~/.uah/cache/compaction-lab/sessions`, never `~/.uah/sessions`.

The run has these parts:

1. The plan (`Plan`) is a JSON file. It names the sessions, the rounds, the strategies (`ProbeStrategies`), the probes (`Probes`), the repeats, the model, and the effort. `session_rounds` gives one session other rounds. With `last_reached`, a strategy that does not reach a planned round is probed at its last round. `max_calls` is the limit for all model calls of the run: summaries, remote compactions, references, probes, and judgments. Each request counts, and a summary's retries on an overflowing context are requests too: the summary and reference clients do not retry by themselves, so each request the provider sees is one count. A file keeps the count, so the limit applies over all starts of the run. A strategy that is not on this branch shows as skipped. S1a and S1b are what a session on openai-codex does (`chainProduction`): `Automatic` with uah's default settings and the real remote compaction. They elide first (S1a with stubs, S1b with whole calls deleted), then ask the provider. The local summary runs only when the remote call fails. S1a sets the stub shape and S1b the delete shape (`stubbing`, `deleteElision`), so that `ShapeAuto` does not choose for them. S1c is S1a with the ledger capped at `LargerLedgerTokens` (4,000; `ProductionLedger`). S3 is Codex's local summary with Codex's prompt (`CodexPrompt`). S4 is the [hybrid strategy](#the-hybrid-strategy) (`UahHybrid`, `chainHybrid`): `Hybrid` with uah's defaults and `ShellChanged` for the changed files; its summary calls read raw items only, so the replay's cache keys them by those items and `HybridPrompt`. S5 is Claude Code's shape (`ClaudeCodeStyle`): it covers everything but the pending turn, with no elision. The request after it keeps every earlier user message word for word, with a note that standing instructions still apply and one-time approvals do not. The summary has nine sections and is written after an `<analysis>` scratchpad, which `SummaryOf` drops. `Reload` adds what Claude Code loads again, as far as the history shows it: the bodies of the skills used (`LoadedSkills`) (5,000 tokens each, 25,000 in all), and the last output that read each of the five files touched last (5,000 tokens at most, else the path only).
2. Each session has one model for its probes, its summaries, and its remote compactions. By default, this is the model that its settings file names, because reasoning items are valid only for the model that made them. `probe_models` can name another model. `model` is the model of the references and the judge.
3. The prepare stage (`Prepare`) captures the history of the session. It replays the chained strategies up to the highest round of the plan, with real summaries (`Live`, cached by the hash of the view). The cut of a strategy at a round is the request point where it compacted. S0 (the raw history) and S00 (an empty session) run at round 1 only, where all strategies compact first. If the raw history is larger than the window, S0 is skipped.
4. The cut ends at the session item before the turn of the next model response (`itemBefore`). A capture of the session at this item must give the replayed history up to the point (`samePrefix`). The system message and the configuration updates are not part of this comparison. A `view_image` output names the image in the state directory of its capture, so the path of that image store is also not compared (`statePath`). The cut points and the token counts use the estimator of the chained replay. The captures keep pasted images as tag lines (`embedded.Config.RawImages`), as the history that a record covers has them. A session gives the model each pasted image as a `ViewImage` call, and the ID of that call comes from the place of its message in the request, so V1 makes this change after `Apply` (`embedded.WithPastedImages`).
5. The probe session (`WriteProbeSession`) goes in a scratch state directory. It has the session file cut after the item, the rewinds made before the cut, the settings file, and the record of the strategy as the only line of the compaction log. The record gets a time just after the cut, so that no earlier rewind cancels it. The web search log is not copied, as in the chained replay.
6. The probe run (`Exec`) is `uah exec --session <id> --tools "" --sandbox read-only -C <empty directory> --json`, with the model, the effort, and `--max-attempts 1`. The run sends session content, so its provider and endpoint are pinned (`--provider openai-codex` and its `--base-url`, or V1's fake endpoint), and it does not inherit `UAH_LLM_PROVIDER` or `UAH_LLM_BASE_URL`. The run starts in its empty workspace, so the lab and the binary are made absolute first (`ProbeOptions.absolute`), and the run gets absolute paths for its binary, configuration, state directory, and V1's `CODEX_HOME`: a relative `--lab` or `--bin` still works. Each run has one probe and a new copy of the session. Its configuration file turns off automatic compaction, because a cut is at the limit. A valid run has one model response and no compaction (`Answer.Valid`). The run logs at the info level, and `Answer.Transformations` keeps the changes that the provider made to the input of each response (its `input_transformations`), counted by type, action, and reason. Adaptive effort is off. Each run gets a copy of the provider's model list that uah cached (`Exec.Models`), made once per run. Without it, the run uses the bundled list, which does not have gpt-6.2-astra. The model then takes no effort updates, and the request loses the configuration updates of the session. On a model that takes effort updates, the request keeps the configuration updates of the session, and `-e` adds one more update at the end. `effort_updates` (`UAH_EFFORT_UPDATES`) can turn the updates off. The engine makes the system prompt again for the empty workspace and with no tools. Thus it is smaller than the system prompt of the session.
7. The references (`BuildReference`) come from the raw history up to the cut, once for each cut point. One model call gets the goal and the rules from the messages of the user (P1, P2). A second call gets the rules of the agent's own instructions (the system message and the developer messages), so that the judge does not count them as invented (P2). A third call summarizes the end of the raw history (P3). `ExtractFacts` of that end gives the failing commands (P3), without searches that found nothing (`searchMiss`). The changed files (P4) come from `apply_patch` calls, and from the redirections, `tee`, `mv`, `cp`, `rm`, `touch`, and `sed -i` of Bash commands (`ShellChanged`); a `cp` changes its destination only, an `mv` its source too. P5 uses the real next tool call and the next user message. Each point of a reference has an ID. `CompleteReference` adds only the calls that a saved reference lacks, and builds the parts with no model again when their version (`baseVersion`) changes. A reference depends on the plan's tail budget, model, and effort (`RefInputs`, saved in it): plans with other settings in one lab use another file (`Plan.RefName`), and a saved reference built with other settings is not reused.
8. The judge (`JudgePrompt`, `ParseJudgment`) gets the prompt of the test tree with the probe, the reference, and one answer. It does not get the name of the strategy, and the answers come in a random order. P2's judge also reads the messages of the user, so that a task request in an answer is not counted as invented. P2 counts the user's rules (R points) that the judge matched, and P3 the failures of the tail (X points) (`MatchedShare`). P5 asks for a score of 0 or 1, with an example. P4 has no judge: `ScoreFiles` compares the listed paths with the changed files by the end of the path, and then by a file name that only one path on each side has, because a file that the session moved later keeps its name. A listed path can have spaces. A script that writes files is not seen, so the precision of P4 is a lower bound.
9. The report (`ProbeReport`, `report.md`) has numbers only: the cuts, the scores, the other measures, the tokens and seconds of each kind of call, and the checks V1 to V4.

`--v1` is a check that calls no model. It runs the real binary against a fake local endpoint (`FakeModel`) with a made-up login. For each cut, it compares the input items of the request with `Apply` of the record and the probe. It also compares the model, the effective effort, and the tools. The offline runs cannot get the provider's model list. Thus a model that is not in the bundled list (gpt-6.2-astra) takes no effort updates in V1, but it can take them in a live run. If the prepare stage ran, `--v1` uses its cuts. `--v3` sends ten judged answers to the judge again, and none when no answer is judged yet.

Answers, references, and judgments stay in `~/.uah/cache/compaction-lab/probes/`. Each stage saves its results and skips the results that an earlier start saved. If the plan changes its cases, the run stops: give the plan a new name.

`evalrun/testdata/sessions` is a synthetic session recorded on the embedded engine with `fakellm` (`TestRecordFixtures -update`); `TestRun_Fixtures` holds the strategies to their bounds in `go test`, and `TestRunChain_Fixtures` holds the chain to its bounds with a 9,000-token window, which compacts it at least three times; S4 and S5 load skills again, which that window cannot hold, so `TestRunChain_Hybrid` replays S4 alone and checks its log and state. `TestProbeSession_SendsTheRecordsView` opens each strategy's probe session of the fixture on the embedded engine and checks that the request is the record's view, with S2's item from `FakeModel`.
<!-- /memoria:section -->

<!-- memoria:section id="meter" files="window.go" -->
## The context meter

`PercentLeft` is Codex's "N% context left": it treats 12,000 tokens as always in use (the system prompt and tools), so a fresh session shows 100%.

```text
effective = window − 12,000
left      = round(100 × max(effective − max(used − 12,000, 0), 0) / effective)
```

The TUI uses the last response's input plus output tokens as `used`. A compaction clears the meter until the next response.
<!-- /memoria:section -->

<!-- memoria:section id="failures" files="summary.go log.go" -->
## Failures

A failed compaction never loses the request: it goes out uncompacted, and the engine reports the failure (`engine.Compacted` with `Err`). The exception is a request estimated to be over the model's window, which the provider can only refuse: it stops the run with the failure instead.

| Failure | What happens |
| --- | --- |
| The provider rejects the summary call, or it times out | Reported; the request goes out uncompacted. |
| The model answers without text | Reported as a failure (`llmcall.ErrNoText`); Codex would store "(no summary available)" and drop the history, which loses more. |
| The summary input overflows the window | Trimmed and retried, as in [The summary call](#the-summary-call). |
| The provider answers a remote compaction without an item, or fails, or the engine cannot save its record | The local summary runs instead, as in Codex. For a record that cannot be saved, the engine runs the strategy again without the remote compaction. |
| The history of a remote compaction is estimated to be over 95% of the window | The newest tool outputs go as stubs (`ElideToFit`) until it fits, as Codex's remote compaction trims them; the record, the ledger, and the stats are of the full history. When it is still over the window with every output a stub, the local summary runs instead, with no remote call. |
| Automatic compaction fails three times in a row | Automatic compaction stops for the rest of the run; `/compact` still works. |
| An automatic compaction leaves the context above the limit | Reported as a warning (`engine.Compacted.Warning`); automatic compaction stops for the rest of the run. |
| `experimental_compact_prompt_file` is missing or empty | The session does not start, as in Codex. |
| The user interrupts during the summary | The call is canceled, reported as interrupted, and no request goes out. |
| A `PreCompact` hook blocks it | Reported as stopped; the request goes out uncompacted. |
| The history does not match the saved record | Reported once; the full history is estimated, and compacted again when it is over the limit, else sent. |
| A compaction failed, and the request is estimated to be over the window | The request does not go out; the run ends with the error, which names the estimate, the window, and the failure. |
| The log has an unreadable line | The line is skipped and logged. |
<!-- /memoria:section -->

<!-- memoria:section id="settings" files="settings.go" -->
## Settings

`Settings` is what the configuration sets; `internal/app` fills it from the keys and the engine reads it. The zero value never compacts automatically, never elides, keeps no calls, and never compacts remotely; `internal/app` sets uah's defaults.

| Field | Key | Default |
| --- | --- | --- |
| `Percent` | `auto_compact_percent` | 90 (0 turns automatic compaction off) |
| `TokenLimit` | `model_auto_compact_token_limit` (Codex's) | none |
| `Model`, `Effort` | `compact_model`, `compact_effort` | the session's current model and effort |
| `Prompt` | `compact_prompt` (Codex's), or the text of `experimental_compact_prompt_file` (Codex's) | Codex's `prompt.md` |
| `UserMessageMaxTokens` | `compact_user_message_max_tokens` | 20,000, at most a quarter of the window (64,000 for a remote compaction) |
| `Elision.AfterCalls` | `compact_elide_after_calls` | 10 (0 turns elision off); the big-output rule is 2,000 tokens after three calls |
| `Elision.Shape` | no key; `UAH_ELIDE_SHAPE` (`stub`, `delete`, `auto`) | `ShapeStub`: outputs become stubs in place. `ShapeDelete` and `ShapeAuto` are for the evaluation until one is chosen |
| `KeepCalls` | `compact_keep_recent_calls` | 5 (0 is Codex's shape) |
| `Remote` | `remote_compaction` | true: on providers that have it (openai, openai-codex) |
| `LedgerTokens` | no key; `UAH_LEDGER_TOKENS` | 8,000 (`LedgerMaxTokens`; 850 before item 164, whose probe S1c measured 4,000 against it) |

`/context` shows the window above `Limit` as the auto-compaction buffer.
<!-- /memoria:section -->

<!-- memoria:section id="extension" files="strategy.go summary.go compaction.go" -->
## Extension points

- **Another strategy.** Write a type with the `Strategy` method. It gets the history, the latest record, and the `Env`, and returns the next record. The engine compactor's `strategy` field holds it (`Automatic` when it is nil). No setting chooses a strategy yet, so to use one, set that field where `internal/engine/embedded/wiring.go` builds the compactor; nothing else in the engine changes. Add it to `evalrun.Strategies` or `evalrun.ChainStrategies` to measure it against the others first, as `Hybrid` is.
- **Another summary call.** A `Summarizer` takes the history as the model sees it and returns the summary and its usage. The engine gives `Summarize` with the configured model and prompt in `Env.Summarize`; `evalrun` gives its recorded or cached summaries.
- **An opaque compaction.** A provider item that the runner cannot represent goes in `Record.Remote`, with a transport that swaps the placeholder for it, as the remote compaction does.
- **Another rewrite.** `Record` and `Apply` are pure functions of the builder's items. A different rewrite keeps the same contract: a record covers a prefix of the history, and its shape guards it.
- **Hooks.** The engine's `BeforeCompact` callback runs as each compaction starts; the `PreCompact` hook attaches there.
<!-- /memoria:section -->
