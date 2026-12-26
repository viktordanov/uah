# Working on uah

Start with `git status -sb` and the task’s base branch. Preserve existing edits. Before editing, read the latest relevant diff and the test for the behavior.

| When you need… | Read |
| --- | --- |
| Purpose, constraints or a decision | [Project model](docs/design/model.md) |
| The current path, owner or test | [Architecture](docs/architecture/README.md) and [package contracts](README.md#code-map) |
| Open work, evidence or the next actor | [Ledger](docs/ledger/LEDGER.md) in the `main` checkout |
| Checkout, engineering and safety rules | [Local rules](docs/ledger/AGENT-RULES.md) and [verification](docs/agents/changes.md) |
| Starting a build or continuing into a release | [Build caches](docs/ledger/AGENT-RULES.md#build-caches) |
| Preparing the input for `uah review` | [Write a review brief](docs/agents/skills/review-brief/SKILL.md) |
| Fixing review findings, or deciding on another round | [Review rounds](docs/ledger/AGENT-RULES.md#review-rounds) |
| Opening a PR | [Contributing](CONTRIBUTING.md) and the [PR template](.github/pull_request_template.md). Report the checks you ran, failures and any help needed. |
| Benchmarks, model updates or packaging | [Tools](tools/README.md) and [release guide](docs/releasing.md) |

The verification and release guides keep their existing paths because the [public README](README.md#development) links to both.

Use `ctx cat @me/index` and `ctx cat @me/method/start` for the shared workflow. Use `@me/skills/grill` for consequential choices, `@me/skills/ledger` for tracked work and `@me/skills/reflect` at close. For status, see `@me/skills/ledger#status.md`. Contributors without CTX can use the local references directly.

The lead maintains the ledger on main. Locate it with `git worktree list`. Implement in isolated sibling worktrees. The owner’s brief sets scope, review limits and publishing authority. Keep experiments in disposable homes. Never inspect credentials or drive the owner’s desktop.
