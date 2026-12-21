# When should UAH delegate?

## Summary

**Keep parent-led delegation. Test a clearer handoff before adding teams.** UAH can run independent workers together and collect results while the parent works. Its instructions require explicit authorization. A one-shot `uah exec` can still return success before a worker reports.

An older benchmark recorded fewer parent polls and lower token use. On four small fixes, asking for four workers more than tripled median estimated cost at the same pass rate. Current-model selection and cost remain unmeasured.

## What must be done

**Owner decision.** Start with a small experiment on finishing and verifying delegated work, keeping the present permission rule. The lowest-cost alternative is to measure today’s behavior unchanged. Defer a shared queue and peer messages until parent relays measurably delay work. This study covers source, historical runs and offline tests.

1. [How often did UAH delegate, and at what cost?](#what-the-benchmark-shows)
2. [What does a worker receive and return today?](#how-uah-hands-off-work)
3. [Where would Claude Code teams help?](#what-claude-code-adds)
4. [Which changes should we test first?](#experiments-in-priority-order)
5. [How to repeat the offline check](#repeat-the-offline-check)

## What the benchmark shows

The [October 2026 archive](../../../tools/agentbench/history/2026-10-06-subagentcalm.jsonl) covers 136 runs on GPT-6.1-sol at high effort.

| Request | Runs with a child | Children when used |
|---|---:|---:|
| One per package, three tasks with explicit counts | 96/96 | 3, 3 or 4 as requested |
| Use subagents if helpful, branch review | 11/32 | 1 |
| Fix four independent bugs, no mention of agents | 0/8 | — |

The review prompt explicitly permits delegation. Its 11 cases give no evidence of unsolicited spawning. See `tools/agentbench/testdata/tasks/` under `go-branch-review/task.json:2`, `go-subagent-audit/task.json:2` and `go-subagents-{investigate,feature-merge,four-fixes}/task.json:2`. These prompts are unchanged since `1eaf7844`.

**Same bugs, different instructions.** Only `task.json` differs between the audit and four-fixes directories. Both ask for regression tests. The latter adds a worker per package and a final suite run. The table shows medians across variants A and B, repeats 1–4 in both.

| Four fixes | Passed | Requests | Input tokens | Estimated cost | Wall time |
|---|---:|---:|---:|---:|---:|
| No delegation request | 8/8 | 5 | 104,670 | $0.072 | 305 s |
| Four workers requested | 8/8 | 30 | 562,075 | $0.238 | 547 s |

Even after subtracting cached tokens on each run, median input rose from 21,711 to 85,804 tokens. The four-worker runs cost more in both variants. Run order, load, integration instructions and waiting behavior varied. These observations cannot establish a causal slowdown or predict current costs.

**When the model could choose.** In the 32 branch reviews, 20 of 21 solo runs passed and 9 of 11 delegated runs passed. Median estimated cost was $0.048 solo and $0.088 with a worker. That split was self-selected. The sample supports measuring when delegation pays, with no conclusion about which choice caused a failure.

**Item 140 reduced polling.** Comparing A repeats 9–16 with C 1–8 in the same window, parent requests during child work fell from 140 to 95. Timeouts fell from 39/90 to **1/68**. Both passed 31/32, with input down 11% and wall time roughly flat. Live notifications, longer waits, revised guidance and answer deduplication changed together. The raw counters agree with the table despite the zero-timeout recap. See `docs/design/subagents.md:219–263`, `docs/design/agent-tuning.md:325–338,370` and `docs/ledger/LEDGER.md:317`.

## How UAH hands off work

All local references are to `viktordanov/uah` at `1eaf4bd7523fd2126f8125ab68e7717e8c1d17f1`, with `uah-core v0.16.0` (`go.mod:27`).

**Who decides.** The base prompt encourages parallel reads. The `spawn_agent` description requires a direct user request or applicable AGENTS.md or skill instruction. A request for thorough research or a role definition alone is insufficient. It asks the parent to keep immediate blockers, delegate independent work, separate write sets, avoid duplicate work and status pings, and collect changed paths. The dispatcher checks tool availability, depth, arguments, model, role and slots. It does not infer permission from user text. Tools default on. `--subagents off`, depth zero or denying `spawn_agent` can enforce a restriction. See `internal/instructions/default_prompt.md:120`, `internal/agents/prompt.go:20–65`, `internal/app/agents.go:30–100`, `internal/agents/ops.go:33–73,202–219` and `cmd/uah/exec_script_test.go:186–215`.

**The five tools.** Each call runs as an independent `uah.agent` job. This allows multiple spawns per turn. The root owns child IDs. Workers cannot contact siblings or claim shared tasks through these tools. See `internal/app/setup.go:182–184`, `internal/engine/embedded/tools.go:310–327`, `internal/engine/embedded/agenttool.go:42–93`, `internal/engine/embedded/agentjobs.go:39–60` and `internal/agents/ops.go:270–277`.

| Decision | Current behavior | Evidence in `internal/agents/` |
|---|---|---|
| Start | `spawn_agent` returns an ID and nickname. Six open regular children by default, depth capped at one. A completed child occupies a slot until closed. User-started `/review` follows its own path and is excluded from that count. | `tools.go:45–52,82–96`, `manager.go:19–35,242–252`, `review.go:49–65` |
| Supply context | Plain text is required. A fresh worker gets its task, prepared context and inherited instructions. The parent writes any summary. There is no structured `items` or automatic summary option. `fork_context:true` copies history up to the spawning request, including applicable compaction, and rejects an explicit role. | `prompt.go:72–90`, `ops.go:76–96,115–144`, `fork_test.go:49–144`, `../engine/embedded/fork.go:29–54` |
| Send a correction | `send_input` normally queues another run after the current one and also reuses a finished worker. `interrupt:true` stops current work first. A regular child retains the answers from queued runs. | `ops.go:312–362`, `agents_test.go:97–142` |
| Wait | A single `wait_agent` over remaining IDs returns when one finishes and includes all listed workers that have finished by then. Remove finished IDs before waiting again. Two separate waits issued together can hold up the parent until both return. Default maximum is one hour, with a one-minute minimum unless configured lower. | `ops.go:364–405`, `tools.go:29–35,209–234`, `parallel_test.go:45–105`, `../engine/wait.go:5–10`, `../engine/embedded/wake.go:20–61` |
| Recover | `close_agent` stops work and frees the slot. `resume_agent` checks the saved parent and whether the session is in use. Reopening from disk starts pending until new input. The record of role, nickname and task is best effort. A missing role can fall back to the default. Interrupted jobs already started are failed on recovery to avoid repeating work. | `ops.go:221–251,463–524,540–583`, `record.go:10–55`, `../engine/embedded/agentjobs.go:39–54` |

**Context and authority.** A child normally shares the workspace, applied permission mode and grants. Approvals route through the parent. User questions need opt-in and an interactive asker. User and trusted project roles can narrow tools, set model and effort and add instructions. Markdown `isolation` and `maxTurns` are unsupported. Write assignments create no worktree or path lock. See `internal/agents/manager.go:290–339,373–388`, `internal/agents/ask.go:13–65`, `internal/agents/markdown.go:17–34` and `internal/agents/scope_test.go:74–144`.

Fresh and forked children share the root cache key. Ordinary unscoped children even see the parent’s agent schemas at the depth limit, then get a refusal if they call them. A role with selected tools changes that prefix. Use a short fresh brief for independent tasks. Consider a same-model, same-effort fork when a worker would otherwise reconstruct long relevant history. In the older provider probe only 3,584 of 4,665 tokens were cached on the first child request. Matching a prefix does not guarantee cache hits. See `internal/agents/ops.go:227–234`, `internal/app/agents_parity_test.go:52–155`, `internal/engine/embedded/scope.go:71–89` and `docs/design/subagents.md:194–212`.

**Completion.** A worker returns its answer through a wait or a notification. A later wait can point back to the answer. Verified tool outcomes travel separately from the worker’s prose. A live run gets a developer message on its next request. An idle open session can wake automatically unless stopped by the user. See `internal/agents/status.go:73–103`, `internal/agents/outbox.go:105–131,235–257`, `internal/engine/notification.go:20–47` and `internal/session/inject.go:19–30,75–87`.

**Stopping a worker.** An idle parent has no live run to interrupt. The user can open `/agents Ada`, steer the worker or press Esc twice there to interrupt that worker directly. The worker stays open. This already covers the older individual cancellation request (`internal/session/dispatch.go:220–234`, `internal/tui/state/agents_test.go:55–98`, `internal/agents/watch.go:52–75`).

**One-shot exit is different.** With no more stdin, `uah exec` starts closing at parent idle. Closing the engine closes children. The parent’s success can therefore reach a script without a worker’s result (`cmd/uah/run.go:119–134,178–186,286–324`, `internal/engine/embedded/engine.go:286–300`, `internal/agents/manager.go:431–456`).

| Scripted one-shot case | Last worker state in JSON | Parent received report | Exit |
|---|---|---:|---:|
| Fresh child, reply held until exit | running | 0/5 | 0 |
| Fork, reply held until exit | running | 0/5 | 0 |
| Fresh child, release reply and call `wait_agent` | completed | 5/5 | 0 |
| Fork, release reply and call `wait_agent` | completed | 5/5 | 0 |

The [fixture](research202_test.go.txt) forces a spawn on a plain summarization request. This confirms that the authorization wording depends on model compliance. Only the fork received a 16,000-byte parent marker. All cases shared the parent’s cache key and tool definitions. The five agent definitions totaled 8,254 raw JSON bytes per sampled worker request. This measures neither billed tokens nor the frequency of early answers. The control changed both worker readiness and waiting.

## What Claude Code adds

The comparison uses Anthropic’s living documentation from 2026-12-21, when [v2.1.353](https://github.com/anthropics/claude-code/releases/tag/v2.1.353) was current. No Claude sessions were run.

- **Selection and context.** Claude can choose a [subagent from its description and the task](https://code.claude.com/docs/en/sub-agents#understand-automatic-delegation). Ordinary workers usually start in the background with a fresh brief. [Forks](https://code.claude.com/docs/en/sub-agents#how-forks-differ-from-other-subagents) inherit the conversation and share the prefix. Claude can [resume a worker](https://code.claude.com/docs/en/sub-agents#resume-subagents) by message without teams. Even [named subagents can exchange messages](https://code.claude.com/docs/en/agent-teams#compare-with-subagents) in supported configurations.
- **Coordination.** [Teams](https://code.claude.com/docs/en/agent-teams#how-claude-starts-agent-teams) are experimental, disabled by default and interactive only. Once enabled, naming a worker can create a teammate automatically, except for forks or a call requesting isolation. Each teammate loads project context and a brief without the lead’s conversation. Users and peers can contact it directly. [Local mailboxes](https://code.claude.com/docs/en/agent-teams#architecture) carry messages, idle reports and failures. With [Task tools](https://code.claude.com/docs/en/tools-reference#task-tool-availability), workers can [claim unblocked tasks under a file lock](https://code.claude.com/docs/en/agent-teams#assign-and-claim-tasks). Newer models can lack those tools by default. Claims protect ownership of a task, leaving concurrent file edits to the team.
- **Cost and recovery.** Separate contexts, coordination turns and time spent active add cost. Anthropic’s [roughly sevenfold token estimate](https://code.claude.com/docs/en/costs) compares teams in plan mode with standard Claude sessions. No corresponding UAH estimate exists here. [Task state can lag and resuming can leave in-process teammates stopped](https://code.claude.com/docs/en/agent-teams#limitations). Messages cannot authorize actions on the user’s behalf. [Permission prompts](https://code.claude.com/docs/en/agent-teams#permissions) still reach the lead.

**Where a team helps.** For `go-subagents-investigate`, launch three diagnoses and let the parent alone write `findings.json`. A shared queue adds little to three fixed assignments. When each diagnosis generates new checks, one worker could invalidate a peer’s hypothesis while the lead integrates another finding. Direct messages save a relay. Shared claims become useful when workers finish at different times and can pick up new checks. For one tightly coupled fix, start with parallel reads in a single session.

**Codex offers an intermediate option.** In [rust-v0.179.0](https://github.com/openai/codex/releases/tag/rust-v0.179.0), the [feature registry](https://github.com/openai/codex/blob/rust-v0.179.0/codex-rs/features/src/lib.rs#L1880-L1885) marks `multi_agent_v2` stable with its default flag false. Client settings can differ. The [tool definitions](https://github.com/openai/codex/blob/rust-v0.179.0/codex-rs/core/src/tools/handlers/multi_agents_spec.rs#L156-L281) separate a message that leaves an idle agent idle from a follow-up that starts work. [Mailbox waits, agent listing and interrupt](https://github.com/openai/codex/blob/rust-v0.179.0/codex-rs/core/src/tools/handlers/multi_agents_spec.rs#L324-L422) provide visibility without shared claims. [Structured `items` belong to v1 and v2 defaults to inheriting all turns](https://github.com/openai/codex/blob/rust-v0.179.0/codex-rs/core/src/tools/handlers/multi_agents_spec.rs#L606-L714). UAH could borrow task labels and separate message delivery from starting work while preserving fresh context by default.

## Experiments in priority order

1. **Small, finish reliably.** Try a brief that names the owner, write scope, expected evidence and return format. Have the parent wait on all *remaining* IDs, record failures and verify the combined result before answering. Compare with today’s guidance. For headless scripts, test reporting unresolved worker IDs at exit before considering a stricter failure mode. An unconditional wait can hang on intentionally abandoned work. Include user stops, timeouts, worker errors and queued corrections in the offline checks. The [prompt comparison](../200-prompt/research.md#what-to-test-separately) identifies a conflict between minute-by-minute updates and long waits.
2. **Medium, measure when splitting pays.** In a separately authorized trial, alternate solo, explicitly permitted discretionary and explicitly assigned runs on the same fixtures, with identical verification. Include small fixes, slow independent diagnoses, a shared-file control and a long prior conversation. Compare fresh briefs and same-effort forks separately. Hold model, effort, environment and provider load comparable. Start with eight repeats per case and report spread. Require equal or better verified outcomes and lower time to a correct answer or cost per pass. Track unauthorized spawns, early exits and incomplete handoffs independently.
3. **Larger, only for demonstrated coordination delays.** Count parent relays and time blocked on another worker’s finding. Test named, bounded messages with no automatic wake first. Add claims only if skewed workloads still leave workers idle. Before any shared queue, specify single-owner transitions, cancellation, stale claim recovery and how to reconcile effects after a restart. Preserve the user’s permission boundary and surface sender identity.

UAH owns selection, prompts, lifecycle, UI and benchmark attribution. Extend `tools/agentbench/bench/agentuse.go:14–47,186–304` and `tools/agentbench/bench/parse_uah.go:287–310` to distinguish attempted spawns, accepted workers, waits, relays, duplicated work and verified reports. Include parent **and** children in requests, cached and uncached input, output and cost. Measure CPU and retained memory with multiple sessions. Provider usage and coordinator timing originate in core. Investigate runtime changes there only if traces point to a bottleneck, and verify both hosts (`docs/design/model.md:13–27,39–43`).

## Repeat the offline check

The tests used a clean archive, Go 1.27.5, disposable homes and the repository’s loopback fake provider. All 24 selected existing tests passed, including concurrency, parity, notifications, waits, resume, CLI switches and the agent view. The original three cases passed five times each. An independent run with the race detector added the forked wait control and checked the final worker state in every case. All 20 cases passed. No private sessions, live model calls or desktop input were involved.

With dependencies cached, from the checkout containing this note, run the focused reproduction below. The fixture stays outside the production package.

```sh
job=$(rtk proxy mktemp -d /private/tmp/uah-202-synthetic.XXXXXXXX)
cache=$(rtk proxy mktemp -d -t uah-202-synthetic-go)
mods=$(rtk proxy go env GOMODCACHE)
rtk proxy mkdir -p "$job/src" "$job/home" "$job/home-202" "$job/codex" "$job/tmp"
rtk proxy git archive 1eaf4bd7 | rtk proxy tar -x -C "$job/src"
rtk proxy cp docs/ledger/202-agent-delegation/research202_test.go.txt "$job/src/cmd/uah/research202_test.go"
rtk proxy env -i PATH="$PATH" HOME="$job/home" SHELL=/bin/bash UAH_HOME="$job/home-202" \
  CODEX_HOME="$job/codex" TMPDIR="$job/tmp" GOCACHE="$cache" GOMODCACHE="$mods" \
  GIT_CONFIG_NOSYSTEM=1 GOPROXY=off GOWORK=off GOSUMDB=off \
  go -C "$job/src" test -race -count=5 -v -run '^TestResearch202$' ./cmd/uah
```

For the historical table, use `tools/agentbench/history/2026-10-06-subagentcalm.jsonl:1–136`. Group by `task` and `metrics.subagents`. For the two matching fixtures, filter by `variant` and `repeat` as above and take medians of `metrics.requests`, `metrics.tokens.input`, `metrics.cost_usd` and `metrics.wall_ms / 1000`. Compare the directories with `rtk proxy diff -rq`. For uncached input, subtract `metrics.tokens.cached` from `metrics.tokens.input` per run before taking the median. Count `passed` within each group.
