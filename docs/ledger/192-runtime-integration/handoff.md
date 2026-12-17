# UAH v1.24 handoff and earlier P11 trial

[192 in the ledger](../LEDGER.md#192--runtime-integration-for-v124) · [Results and limits](results.md) · [Branch map](../RUNTIME-VIEW.md) · [Publishing runbook](../../releasing.md)

**Current build.** See the [integration checks](release-checks.md) for the published uah-core v0.13.0 and uagent v0.10.1 dependencies. The [combined preview](../../design/P16-scale/README.md#try-it) supersedes the earlier P11 trial below. Its local workspace is useful for comparisons. The pinned app builds with `GOWORK=off`.

## Try it

On the development Mac, run `/tmp/uah-1.24-preview/demo`. Page through the synthetic history, ask `/btw what is the word?` and follow up in the panel. Press Esc and enter `check` in the main chat. The local responder looks for the side word in the request, so leave it out of the main prompt. Use `/quit` to exit. The helper supplies scripted replies on loopback and removes its temporary home and workspace on normal exit.

| Command under `/tmp/uah-1.24-preview` | Purpose |
| --- | --- |
| `./demo side` | A short conversation with the same side question exercise |
| `./demo compact` | Hold the summary while two commands run, then verify the exact tail after restart |
| `./demo goal` | Pipe a goal with an interim answer and compare stdout to the file |
| `./demo check` | Check the goal, compaction and 197-run resume without a terminal |
| `./uah --version` | Identify the real CLI. Running it directly uses the normal UAH configuration |

The demo is disposable. Keep the two branches for rebuilding. The program and test revisions below correspond to [P11](../../design/P11-many-instances/README.md). After the build, `2418dd19` changed only the editor test to tolerate wrapping under long temporary paths. Later evidence commits change documentation only.

| Repository | Start | Tested revision | Dependency |
| --- | --- | --- | --- |
| uah-core | `1eaf140963fc6d7f414c486927c36ccb86fc79c3` (v0.12.0) | `1aad5642d609df935fcb0c4f6ec5793449c91ebf` | Standalone runner and library |
| uah | `1eaf9e32bb63402266b9c5869f0ae75905abff0d` | `44636c253e1fd489789d5f43540eecb820cb8fe8` | Local core plus uagent v0.10.0 |

The original measurements used UAH `1eafb061`. The [first trial](results.md#current-main-and-checks) at `1eafff50` included main through `1eaf45dd` and PR #18. The [worker comparison](../../design/P11-many-instances/method.md) measures that first trial against the pair above, including local main through `1eafba9d` and PR #17. The core library now supplies `ReleaseIdleInput`. The local workspace reproduces that trial with its original pins.

### Rebuild the CLI

Use clean checkouts of the revisions above. A temporary workspace outside both repositories lets Go select the local core. The binaries work without that workspace. Keep it outside any workspace where you will run unrelated Go commands.

```sh
set -eu
W="$HOME/Projects/Code/uah-worktrees"
D=$(mktemp -d /private/tmp/uah-local.XXXXXXXX)
(cd "$D" && GOWORK=off go work init "$W/runtime-1.24" "$W/core-1.24")
cd "$W/runtime-1.24"
GOWORK="$D/go.work" go list -m -f '{{.Path}} {{.Version}} {{.Dir}}' \
  github.com/viktordanov/uah-core github.com/viktordanov/uagent
GOWORK="$D/go.work" go build -mod=readonly -p 2 -o "$D/uah" ./cmd/uah
(cd "$W/core-1.24" && GOWORK=off go build -p 2 -o "$D/uah-core-runner" ./cmd/uah-core-runner)
"$D/uah" --version
```

The example leaves the version at the development default. The provided CLI carries `v1.24.0-dev.44636c25`. The launcher source and separate workspace are in the trial directory. Do not copy the development version string to a different revision.

## Runtime decisions

- **Keep Go and a separate library.** The engines share record encoding, provider facts and shell recovery. The product owns account selection, UI, permissions and compaction policy. The existing runner protocol works. P13 subsequently improved recovery scanning in uagent v0.10.1.
- **Keep early summaries opt-in.** `UAH_BACKGROUND_COMPACTION=on` is an environment override. It can incur an unused request. There is no new TOML key to add to `config.NewSettings`. The reference, guide, README and built-in customization skill cover the switch.
- **Keep side chats local to an open panel.** Closing cancels and drops its contents. Follow-ups stay in the open panel. There are no side tools, forks or saved continuations. The model still receives the fixed excerpt and submitted text. Its retention policy applies.
- **Accept the history tradeoff explicitly.** Older visits can require replay. The transcript keeps a live tail and complete runs. Search metadata and pinned selections still use memory. No log is mapped into a process. See the [history study](../../design/P9-mapped-history/research.md).
- **Keep future work separate.** Item 189 owns MCP tasks, deferred tools, grouped skills and plugin hooks. Items 190 and 191 cover multiple logins and worktree UX. There is no plugin host, JavaScript dependency, login change or speculative model send in this candidate.

## Release only after approval

1. Review the [library releases and application checks](release-checks.md). The verified pin commit is `1eafc1b4`. Do not repeat the library releases for the same source.
2. Recheck local and upstream heads. Reconcile any changes since that commit on a release branch. Use the clean clone and isolated sandbox procedure in [pin and test](../../releasing.md#2-pin-and-test).
3. Repeat runner parity, recovery, [the matched suite](measurement.md#matching-final-run), [concurrent workers](../../design/P11-many-instances/method.md#compare-the-builds), both lint targets, build, race, Memoria and package checks. Verify the unpacked host version.
4. Refresh the minor title and release notes from the previous tag. Compare against v1.23.3 or any newer release and exclude fixes already shipped. Recheck intervening work by the owner. Follow [publication](../../releasing.md#5-publish-main-then-the-tag) for main CI, Memoria, conditional agentbench, tag and release assets. Verify all four archives, checksums and notes.
5. Follow [Homebrew and AUR](../../releasing-packages.md). Audit, install and test before updating the tap. Build the AUR package on minima. Leave only `PKGBUILD` and `.SRCINFO` for the owner's signed push. Record the actual versions, hashes, workflow IDs and package state in the ledger. Retire the integration trees only once their tips are on the matching mains.

A failed check stops publication. Keep the old dependency pin or follow the previous release while investigating. Before removing shared API use, revert the dependent UAH adoption together with any dependent tests on a new branch. After a release use a corrective version. Never move a tag or discard a session log. An older runner may repeat an uncertain command on resume, so keep sessions with interrupted work on the verified pair until recovery has been reconciled.
