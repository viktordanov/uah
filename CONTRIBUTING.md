# Contributing to uah

A bug report, a prototype and a finished patch are all welcome. You can open a pull request directly against `main` without filing an issue first.

## Show the problem

For a bug, give the shortest steps that reproduce it, what you expected and what happened. Include `uah --version` and the parts of your setup that matter, such as the terminal and tmux version for a display bug. For an idea, describe what you do today and what would make it easier. Remove secrets and private session content from examples.

## Send a patch or hand off a prototype

Keep one change per PR. Open a **draft** if you want feedback on an approach or help finishing it. Say what already works and where someone else could pick up. If a check fails, say which one and what you tried.

When you mark a PR ready, the **PR description** check looks for two filled sections in the [template](.github/pull_request_template.md). A sentence under each is enough. If you use an agent or the CLI, keep the same headings. Editing the description reruns that check.

- **Change** — What gets better, and how can someone try it? Link a related issue if there is one.
- **Checks** — Which commands or manual steps did you try, and what happened? Include failures and explain anything important you skipped.
- **Handoff** is optional. Name the remaining work or the decision you want help with.

### Example draft

```markdown
## Change
Click a PNG link in tmux to preview it in the current pane. Esc returns to the conversation.

## Checks
Tried a tall PNG in foot with tmux 3.6. It fit the pane and Esc closed it.
I only have one terminal to test with. Memoria still lists the TUI README.

## Handoff
Could someone try two attached clients with different screen sizes and help review the TUI docs?
```

## Check your change

Use the Go version in [go.mod](go.mod). Start with a test that demonstrates the behavior and run the affected package, for example `go test -race ./internal/tui/render`. The test suite needs no model account. For a docs change, check the text, links and Memoria.

Use a short commit subject such as `fix(tui): keep the preview inside the pane`. Before merge, run the [full checks](docs/agents/changes.md#finish-and-hand-off). [scripts/lint](scripts/lint) runs the `golangci-lint` version pinned in the [CI workflow](.github/workflows/ci.yml) for both Linux and macOS, and builds it the first time. A newer release can report issues on unchanged lines.

```sh
env SHELL=/bin/bash go test -race ./...
scripts/lint
scripts/memoria-pin check
```

Some CLI tests run Bash snippets through `$SHELL`. The `env` prefix selects Bash just for the test run, even if your login shell is fish.

### If Memoria fails

The wrapper needs Python 3 and [Memoria](https://github.com/viktordanov/rs-memoria) on your path. It prints the required version if yours is missing or different.

If you see `review_pending`, editing a README alone may still leave the check red. Run `scripts/memoria-pin review` to see which documents need attention. Follow the [review steps](docs/documentation/memoria.md#review-loop), commit the generated `memoria.lock` with the change and rerun `scripts/memoria-pin check`.

If a full review is beyond the scope of your prototype, list the pending documents in **Handoff** and leave it as a draft. Never acknowledge a review you haven't done.
