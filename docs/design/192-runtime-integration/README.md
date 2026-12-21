# 192 · Runtime integration for v1.24

[Project decisions](../model.md) · [Measurement guide](../performance.md) · [Release evidence](release-checks.md#application-release)

The standalone and embedded paths shared storage and provider work in core. Item 195 relied on 193’s record rules. Provider work (194) could proceed independently. Bounded history (P9) preceded the side panel (187). The 186–188 conversation changes met the core changes in UAH, then 189 and 196 joined the release with PRs #19–21.

1. [Revisions and checks](#revisions-and-checks)
2. [Evidence](#evidence)
3. [Repeat the offline checks](#repeat-the-offline-checks)

## Revisions and checks

| Question | Where to verify |
| --- | --- |
| Which pair was tested? | [Original pair](results.md), [P11](../P11-many-instances/README.md), [P12](../P12-allocations/README.md) and [P13–P16](../P16-scale/README.md) used different builds. [Final comparison](release-checks.md#final-comparison-with-v1233) uses the application tag with core v0.14.0. |
| Can an interrupted action run again? | [195](results.md#correctness-and-review) exercised both runners. Reconcile by operation and run, including late completions and reused call IDs. An uncertain dispatch stays unknown. Older runners can repeat effects. |
| What shipped with the supervisor? | [196](../196-runtime/README.md) explains the import switch and the unpublished compatibility experiment. [189](../189-mcp-upgrade/README.md) scopes the MCP change. |
| How did the work join? | The original branch map and acceptance plan are in `git show 1eafdb0e:docs/ledger/RUNTIME-VIEW.md` and `git show 1eafdb0e:docs/ledger/192-runtime-integration/plan.md`. Those are historical checkout names. |

## Evidence

Compare rows only within the named control and candidate pair.

- [release-checks.md](release-checks.md) records the library tags, pins and measurements behind [uah v1.24.0](https://github.com/viktordanov/uah/releases/tag/v1.24.0).
- [trial/release-core.csv](trial/release-core.csv) preserves five observations per case and tag for both core versions.
- [trial/release-scenarios.csv](trial/release-scenarios.csv) records three independent runs and eight groups sharing one synthetic history.
- [trial/release-workers.csv](trial/release-workers.csv) preserves the first comparison with v1.23.3. [trial/release-recheck.csv](trial/release-recheck.csv) repeats it after #19 and #20.
- [trial/release-final.csv](trial/release-final.csv) compares 16 workers at v1.23.3 and the final v1.24.0 commit, including #21 and uah-core v0.14.0.
- [results.md](results.md) compares the original builds, including memory costs and limits.
- [trial/method.md](trial/method.md) links the matched measurements and gives repeat instructions.
- [measurement.md](measurement.md) explains the starting snapshot, caveats, commands and matching final run.
- [main.json](main.json) records the local main control at `1eaf704c`.
- [start.json](start.json) records the combined UAH starting point at `1eaf9e32`. Compare the final build to this one.
- [repeat.json](repeat.json) preserves eight follow-up reports for the initial comparison alerts.
- [core.txt](core.txt) contains five observations for each of 12 uah-core v0.12.0 benchmark cases.
- [profile.txt](profile.txt) contains selected allocation samples for the large load, turn and fork workloads.

All measurements here use synthetic inputs. Each comparison names its own revisions.

## Repeat the offline checks

Run the offline checks from the release checkout. They exercise side chat isolation, the tail retained after background compaction and the final answer from a headless goal.

```sh
go test -count=1 ./internal/engine/embedded -run '^Test(SideIsolationAfterCompactionResumeAndFork|Embedded_BackgroundCompactionKeepsTheLiveTail)$'
go test -count=1 ./cmd/uah -run '^TestExecGoalOnlyFinalAnswer$'
```

The disposable P11 demo has been retired. The following revisions and rebuild steps describe that earlier [P11](../P11-many-instances/README.md) trial.

| Repository | Start | Tested revision | Dependency |
| --- | --- | --- | --- |
| uah-core | `1eaf140963fc6d7f414c486927c36ccb86fc79c3` (v0.12.0) | `1aad5642d609df935fcb0c4f6ec5793449c91ebf` | Standalone runner and library |
| uah | `1eaf9e32bb63402266b9c5869f0ae75905abff0d` | `44636c253e1fd489789d5f43540eecb820cb8fe8` | Local core plus uagent v0.10.0 |

The original measurements used UAH `1eafb061`. The [first trial](results.md#current-main-and-checks) at `1eafff50` included main through `1eaf45dd` and PR #18. The [worker comparison](../P11-many-instances/method.md) measures that first trial against the pair above, including local main through `1eafba9d` and PR #17. The trial added `ReleaseIdleInput`. Use a local workspace only to reproduce that historical pairing.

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
