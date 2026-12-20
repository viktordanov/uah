# Working on uah

uah is a Go terminal harness. Start with `git status -sb` and the task’s base branch. Preserve existing edits. Before editing, read the latest relevant diff and the test that demonstrates the behavior.

| Question | Read |
| --- | --- |
| Who owns this behavior? | [Trace a turn](docs/agents/modules.md) for the call path, package boundaries and a test for each area. |
| How do I change it and know I’m done? | [Make and verify a change](docs/agents/changes.md) for isolation, focused checks, review and Memoria. |
| How do I open a PR? | [Contributing](CONTRIBUTING.md) and the [PR template](.github/pull_request_template.md). Report only checks you ran and identify anything left for the maintainer. |
| What should I measure or refresh? | [Tools and maintenance](tools/README.md) for local performance, paid comparisons, model updates and package checks. |
| How do I release it? | [Release uah](docs/releasing.md) for library pins, checks, tags and packages. |

Use the [package map](README.md#code-map) for detail on the affected module. Read the [agent rules](docs/ledger/AGENT-RULES.md). Use the owner’s current brief for scope, review limits and publishing authority. Keep experiments in disposable homes. Never inspect credentials or drive the owner’s desktop.
