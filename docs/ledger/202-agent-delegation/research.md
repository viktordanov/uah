# When should UAH delegate?

## Summary

**Give an authorized team a goal and keep one lead accountable for the result.** UAH can run independent workers and collect results while the parent works. Its instructions require explicit authorization. A one-shot `uah exec` can still return success before a worker reports.

**Can workers organize themselves?** [Six teams](autonomy.md) got both snapshots right whether the lead chose the split or received regional assignments. In two further trials the workers got the same goal and a shared notebook while the deployment changed. One pair agreed on responsibilities. The other pair proposed complementary roles almost simultaneously, then both did the new work. Both pairs got the answers right. All four workers read every file. These tiny cases show cooperation is possible and leave its efficiency open.

[All 28 live teams](pilot.md) passed, with 84 workers and 148 synthetic checks run exactly once. In the 24 planned runs, the queue slowed fixed work. When new work appeared, the queue also supplied a missing input. That combination cut median time to verification from 40.2 to 31.8 seconds. Peer messages alone took 41.5 seconds.

**Was the queue necessary?** In [two extra pairs](pilot.md#could-a-fixed-owner-do-as-well), both approaches got the input automatically. Assigning the shared check to one worker up front finished 2.1 and 2.6 seconds sooner with 15 model requests instead of 19. These were predictable checks. Work discovered during open-ended coding may behave differently.

The pilot required delegation. How often today’s model would choose it and whether it would beat solo work remain open. On four small fixes in an older benchmark, asking for four workers more than tripled median estimated cost at the same pass rate.

Fable 5.2’s lead assigned work and let helpers claim new pieces as the proof grew. The experiment leaves open whether shared claims reduce duplication or save tokens. In UAH’s historical fixed assignments, the parent sent no follow-up message in 23 of 24 runs in the final variant.

## What must be done

**Full owner review pending.** I would test clearer reports of unfinished workers in headless runs first. For exploratory teams, compare a shared goal with prescribed assignments on a larger investigation. Keep the current permission rule. Defer a general queue and peer messages until traces show a delay or repeated work that matters.

1. [How often did UAH delegate, and at what cost?](#what-the-benchmark-shows)
2. [What does a worker receive and return today?](#how-uah-hands-off-work)
3. [Where would Claude Code teams help?](#what-claude-code-adds)
4. [What did Fable’s shared database achieve?](#what-the-fable-run-shows)
5. [Can two workers claim the same task?](#when-six-workers-see-the-same-task)
6. [Which changes should we test first?](#experiments-in-priority-order)
7. [How did live teams coordinate?](#three-worker-trial)
8. [Who decided what to work on?](#who-decides-what-to-work-on)
9. [How to repeat the offline check](#repeat-the-offline-check)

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

The original study uses `viktordanov/uah` at `1eaf4bd7523fd2126f8125ab68e7717e8c1d17f1`, with `uah-core v0.16.0` (`go.mod:27`). The Fable follow-up uses `1eaf0b121257eb076c04a7a6d155ed5ac87f6779` in the same repository.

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

**Where a team could help.** If one diagnosis rules out a peer’s hypothesis, sending the evidence directly could save a relay. If several new checks appear while the lead integrates an answer, a free worker could claim one. For one tightly coupled fix, start with parallel reads in a single session.

**Codex offers an intermediate option.** In [rust-v0.179.0](https://github.com/openai/codex/releases/tag/rust-v0.179.0), the [feature registry](https://github.com/openai/codex/blob/rust-v0.179.0/codex-rs/features/src/lib.rs#L1880-L1885) marks `multi_agent_v2` stable with its default flag false. Client settings can differ. The [tool definitions](https://github.com/openai/codex/blob/rust-v0.179.0/codex-rs/core/src/tools/handlers/multi_agents_spec.rs#L156-L281) separate a message that leaves an idle agent idle from a follow-up that starts work. [Mailbox waits, agent listing and interrupt](https://github.com/openai/codex/blob/rust-v0.179.0/codex-rs/core/src/tools/handlers/multi_agents_spec.rs#L324-L422) provide visibility without shared claims. [Structured `items` belong to v1 and v2 defaults to inheriting all turns](https://github.com/openai/codex/blob/rust-v0.179.0/codex-rs/core/src/tools/handlers/multi_agents_spec.rs#L606-L714). UAH could borrow task labels and separate message delivery from starting work while preserving fresh context by default.

## What the Fable run shows

[@vinrambone’s proposal](https://x.com/vinrambone/status/2135054329060966471) suggests giving agents a temporary SQL database to avoid overlap and save tokens. The supplied screenshot was the source for that claim. [Anthropic’s November 9, 2026 report](https://claude.dev/blog/safely-scaling-multi-agent-teams-with-fable-5-2/) describes **1,000 agents** reproducing a formal proof of Fermat’s Last Theorem with an early Fable 5.2. Git and Postgres were their only communication channels. Each had a monitored, offline VM, shell, editor, Lean tools and branch. A gateway tagged identities. SQL had a restricted role and a five-second timeout. A separate job merged changes and a grader checked main (Harness and Safety, figures 1–2).

**The lead still assigned work.** Anthropic specified one lead and 999 helpers. The lead created five initial tables in ten minutes. It broadcast orders in `announce`, staffed crews through `assign` and kept reassigning helpers. Workers exchanged plans and progress in `notes` and recorded commits and checks in `landed`. Anyone could add work to `subtasks`. The first helper to claim a piece owned it. One statement grew into 2,418 tasks. The final theorem passed at 28.7 hours, after a restart near hour 18 (Results, figures 3–6).

**Workers also created the plan.** By hour three the lead let free helpers switch statements on their own. By hour 5.6, 73 helpers had written 756 tasks. Only 16 of those authors were captains. That is evidence of workers defining new work while a lead stayed responsible for the whole proof ([Results, following figure 4](https://claude.dev/blog/safely-scaling-multi-agent-teams-with-fable-5-2/)).

**The token comparison covers the whole proof.** [The December 8 follow-up, figure 5](https://claude.dev/blog/unhobbling-agent-harnesses/) shows 311,734 reads and 36,612 writes by hour 30. Notes alone drew 177,177 reads. The [original figure 4](https://claude.dev/blog/safely-scaling-multi-agent-teams-with-fable-5-2/) excludes most script calls. These counts cannot establish how many tokens coordination consumed. The team used one-third as many output tokens as the earlier Prove2Me effort. The model, team size, tools and starting material changed together. Fable received 60 statements and 47 proved lemmas. Neither article measures duplicate effort or compares messaging and SQL under matched conditions. Database lifetime is unspecified.

**How much could UAH save on messages?** In variant C, all 24 explicit three- or four-worker runs passed. The parent made 80 spawn calls and 65 waits. Both `send_input` calls came in one investigation (repeat 5). After mixing up two packages, the parent requested a redo and then interrupted it. That suggests keeping each package tied to its owner and result. Few parent messages could have been replaced. Waits, status notifications and silent repetition have different costs. This archive cannot identify duplicated checks. See `tools/agentbench/history/2026-10-06-subagentcalm.jsonl:108–136`, especially line 124, `tools/agentbench/bench/agentuse.go:14–42,269–302` and `docs/design/subagents.md:247–264`.

### When six workers see the same task

In the [offline SQLite check](claims.py.txt), six connections competed for six ready tasks. The first two cases forced everyone to read task 1 before any worker wrote. The third let each worker select and claim inside a single update. Each row held for 25 races on each of SQLite 3.54.0 and 3.55.0.

| Claim rule | Workers told they succeeded per race | Distinct tasks taken |
|---|---:|---:|
| Write the last task ID seen | 6 | 1 |
| Take that ID only if still free | 1 | 1 |
| Select and take the next free task in one statement | 6 | 6 |

The second rule leaves five workers to ask again. In the third case the test also cancelled and reassigned task 1 to the same worker. Requiring the current owner, attempt number and an empty report slot accepted only the new report. It rejected reports after cancellation, from an earlier attempt, from a different owner or submitted twice (`claims.py.txt:9–16,23–51,54–71`).

This tests bookkeeping on a local file. A late worker can still edit a file, and two task IDs can describe the same work. The probe measures neither model cost nor speedup. Run `rtk proxy python3 -I docs/ledger/202-agent-delegation/claims.py.txt` with SQLite 3.35 or later. It creates and removes a private temporary database.

## Experiments in priority order

1. **Small, finish reliably.** Try a brief that names the owner, write scope, expected evidence and return format. Have the parent wait on all *remaining* IDs, record failures and verify the combined result before answering. Compare with today’s guidance. For headless scripts, test reporting unresolved worker IDs at exit before considering a stricter failure mode. An unconditional wait can hang on intentionally abandoned work. Include user stops, timeouts, worker errors and queued corrections in the offline checks. The [prompt comparison](../../design/200-prompt/research.md#what-to-test-separately) identifies a conflict between minute-by-minute updates and long waits.
2. **Medium, measure when splitting pays.** In a separately authorized trial, alternate solo, explicitly permitted discretionary and explicitly assigned runs on the same fixtures, with identical verification. Include small fixes, slow independent diagnoses, a shared-file control and a long prior conversation. Compare fresh briefs and same-effort forks separately. Hold model, effort, environment and provider load comparable. Start with eight repeats per case and report spread. Require equal or better verified outcomes and lower time to a correct answer or cost per pass. Track unauthorized spawns, early exits and incomplete handoffs independently.
3. **Larger, only for demonstrated coordination delays.** In real investigations, trace who discovered, owned and verified each check. Compare explicit ownership with a shared queue on work whose dependencies are unknown at launch. Hold delivery of inputs and the cost of running a check equal. The [three-worker trial](#three-worker-trial) uses scripted dependencies.

UAH owns selection, prompts, lifecycle, UI and benchmark attribution. Extend `tools/agentbench/bench/agentuse.go:14–47,186–304` and `tools/agentbench/bench/parse_uah.go:287–310` to distinguish attempted spawns, accepted workers, waits, relays, duplicated work and verified reports. Include parent **and** children in requests, cached and uncached input, output and cost. Measure CPU and retained memory with multiple sessions. Provider usage and coordinator timing originate in core. Investigate runtime changes there only if traces point to a bottleneck, and verify both hosts (`docs/design/model.md:13–27,39–43`).

### Three-worker trial

The [pilot](pilot.md#controls-and-checks) used UAH v1.24.3 and uah-core v0.16.0. UAH defaults to six open workers at depth one. This repository allows three parallel agents (`internal/agents/manager.go:19–36,242–252`, `docs/ledger/AGENT-RULES.md:11`). Each team had three fresh workers and one parent responsible for submitting `findings.json`. The fixture adapted `tools/agentbench/testdata/tasks/go-subagents-investigate/` (`task.json:2–6` and `check/check_findings.py:5–10,22–32`). A disposable SQLite file let the workers try peer delivery and shared claims outside the built-in tools.

**Checks on the grader.** An independent replay of a synthetic run rejected a wrong function, a timeout exit, an unfinished worker, a missing completion and an out-of-scope command. Injecting duplicate starts by the same and a different worker raised both counters while preserving a correct answer.

**Decision rule recorded before the trial (`1eaf47b3`).** Across four matched triples per workload, require no lost passes or permission violations. On changing work, require fewer repeats or less blocked time and at least 10% lower median time to a verified answer at no higher cost per pass than the parent. Count all attempts and all workers. The [results](pilot.md) use the benchmark’s relative token weights because plan charges are unknown. Only the queue with automatic inputs met the rule. The two extra pairs tested a simpler explanation. With the same input delivery, known owners could run their checks in parallel and report immediately.

**Cache sensitivity.** Of 72 initial worker requests, 64 reused 5,632 tokens and eight reused zero. All three workers missed in the last changing-work parent run. Dropping that entire matched triple reduces the queue’s estimated cost advantage from 14.6% to 3.0%. The median time advantage remains 19.3%. On fixed work, giving every first worker request the same 5,632 cached tokens changes the queue from 2.2% cheaper to 15.7% costlier. This arithmetic check moves 5,632 tokens from uncached to cached per miss, holding everything else fixed. The [primary observations](pilot.csv) retain all 24 runs (`pilot-audit.py.txt:56–71,162–163`).

**If UAH ever needs shared claims.** Start with an in-memory list scoped to one team. UAH’s agent manager already knows the parent and children (`internal/agents/manager.go:72–91,225–252`). Let it supply the caller’s identity and check ownership. A submitted result needs independent verification by the parent. Shared notes confer no permissions. Stop accepting results from cancelled attempts. Reconcile uncertain effects before retrying after a restart.

Keep claims out of `uah.db`, the rebuildable session index (`internal/store/README.md:4–7,16–18`, `docs/design/model.md:24–34`). If independent processes need the same list, compare a private temporary SQLite file under the same rules. Passing workers a path and unrestricted SQL would let them bypass ownership checks.

### Who decides what to work on?

**Goal, limits, proof.** A useful team brief defines the outcome, the authority to act, a resource budget and an independent acceptance check. The lead owns coverage and integration. Workers can propose a better split, take an unowned finding or drop a hypothesis with evidence. Keep one writer for each changed file. Independent verification is worthwhile when requested. A worker's proposal cannot enlarge the team's permissions.

UAH's current prompt asks the lead to decompose work in advance (`internal/agents/prompt.go:20–44`). In the [two-worker study](autonomy.md), a broad request let the lead choose the split. Workers had more opportunity to organize when the same goal reached them directly and the update arrived while they were active. The notebook was a test fixture. Briefs, parent tools, reads and timing changed together, so compare behavior across these tests and timings only within the matched pairs.

The missing observation is a worker discovering an unexpected dependency, another accepting it, and someone changing course as a result. Compare on a task large enough for each worker to skip substantial work. Give both arms the same communication channel, budget, input delivery and external checks. Record accepted handoffs, unresolved findings, duplicate **changes**, and time and model usage per verified result. Count deliberately independent checks separately.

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

To reproduce the fixed-assignment counts, select the explicit tasks in variant C.

```sh
rtk proxy git show 1eaf0b12:tools/agentbench/history/2026-10-06-subagentcalm.jsonl |
  rtk proxy jq -s '
    map(select(.variant == "C" and (.task | startswith("go-subagents-"))))
    | {runs: length, passed: map(select(.passed)) | length,
       spawns: map(.agent_use.spawns) | add, waits: map(.agent_use.waits) | add,
       followups: map(select(.agent_use.messages + .agent_use.interrupts > 0) |
         {task, repeat, calls: (.agent_use | {messages, interrupts})})}'
```
