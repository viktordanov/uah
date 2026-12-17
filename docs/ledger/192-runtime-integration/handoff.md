# UAH v1.24 handoff and earlier P11 trial

[192 in the ledger](../LEDGER.md#192--runtime-integration-for-v124) · [Results and limits](results.md) · [Branch map](../RUNTIME-VIEW.md) · [Publishing runbook](../../releasing.md)

**Released build.** [UAH v1.24.0](https://github.com/viktordanov/uah/releases/tag/v1.24.0) pins [uah-core v0.14.0](https://github.com/viktordanov/uah-core/releases/tag/v0.14.0). The runner and supervisor now ship together. See the [integration checks](release-checks.md#application-release) and [runtime migration](../196-runtime/README.md).

## Try it

Run the offline checks from the release checkout. They exercise side chat isolation, the tail retained after background compaction and the final answer from a headless goal.

```sh
go test -count=1 ./internal/engine/embedded -run '^Test(SideIsolationAfterCompactionResumeAndFork|Embedded_BackgroundCompactionKeepsTheLiveTail)$'
go test -count=1 ./cmd/uah -run '^TestExecGoalOnlyFinalAnswer$'
```

The disposable P11 demo has been retired. The following revisions and rebuild steps describe that earlier [P11](../../design/P11-many-instances/README.md) trial.

| Repository | Start | Tested revision | Dependency |
| --- | --- | --- | --- |
| uah-core | `1eaf140963fc6d7f414c486927c36ccb86fc79c3` (v0.12.0) | `1aad5642d609df935fcb0c4f6ec5793449c91ebf` | Standalone runner and library |
| uah | `1eaf9e32bb63402266b9c5869f0ae75905abff0d` | `44636c253e1fd489789d5f43540eecb820cb8fe8` | Local core plus uagent v0.10.0 |

The original measurements used UAH `1eafb061`. The [first trial](results.md#current-main-and-checks) at `1eafff50` included main through `1eaf45dd` and PR #18. The [worker comparison](../../design/P11-many-instances/method.md) measures that first trial against the pair above, including local main through `1eafba9d` and PR #17. The core library now supplies `ReleaseIdleInput`. The local workspace reproduces that trial with its original pins.

### Rebuild the CLI

Use clean checkouts of the tested revisions above, named `runtime-1.24` and `core-1.24` under the same parent directory. A temporary workspace outside both repositories lets Go select the local core. The binaries work without that workspace. Keep it outside any workspace where you will run unrelated Go commands.

```sh
set -eu
W=${W:?set W to the parent of the two historical checkouts}
D=$(mktemp -d /private/tmp/uah-local.XXXXXXXX)
(cd "$D" && GOWORK=off go work init "$W/runtime-1.24" "$W/core-1.24")
cd "$W/runtime-1.24"
GOWORK="$D/go.work" go list -m -f '{{.Path}} {{.Version}} {{.Dir}}' \
  github.com/viktordanov/uah-core github.com/viktordanov/uagent
GOWORK="$D/go.work" go build -mod=readonly -p 2 -o "$D/uah" ./cmd/uah
(cd "$W/core-1.24" && GOWORK=off go build -p 2 -o "$D/uah-core-runner" ./cmd/uah-core-runner)
"$D/uah" --version
```

The example leaves the version at the development default. The original CLI carried `v1.24.0-dev.44636c25`.

## Runtime decisions

- **Keep Go and a separate library.** The engines share record encoding, provider facts and shell recovery. The product owns account selection, UI, permissions and compaction policy. The existing runner protocol works. P13 subsequently improved recovery scanning in uagent v0.10.1.
- **Keep early summaries opt-in.** `UAH_BACKGROUND_COMPACTION=on` is an environment override. It can incur an unused request. There is no new TOML key to add to `config.NewSettings`. The reference, guide, README and built-in customization skill cover the switch.
- **Keep side chats local to an open panel.** Closing cancels and drops its contents. Follow-ups stay in the open panel. There are no side tools, forks or saved continuations. The model still receives the fixed excerpt and submitted text. Its retention policy applies.
- **Accept the history tradeoff explicitly.** Older visits can require replay. The transcript keeps a live tail and complete runs. Search metadata and pinned selections still use memory. No log is mapped into a process. See the [history study](../../design/P9-mapped-history/research.md).
- **MCP discovery is opt-in.** [Item 189](../189-mcp-upgrade/README.md) covers the catalog and connection changes. Grouped skills remain research. Plugins and MCP background jobs were excluded. Items 190 and 191 cover multiple logins and worktrees.

## Release record

Use the [published release](https://github.com/viktordanov/uah/releases/tag/v1.24.0) for the changelog and [the ledger](../LEDGER.md#release-v1240) for package status. Follow the [release checklist](../../releasing.md) for subsequent versions.

An older runner may repeat an uncertain command on resume, so keep sessions with interrupted work on the verified pair until recovery has been reconciled.
