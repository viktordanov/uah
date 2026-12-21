# 203 · Can both hosts reopen the session?

**Yes, on this APFS volume.** Both hosts read the old conversation from its original paths. The first new turn expanded the compressed journal. The old event log stayed compressed. This makes completed run logs the better first target for the [study](research.md).

## Real clients with a local fake provider

On macOS 27.4 arm64, Go 1.27.5, `viktordanov/uah@1eafa4ff` and `viktordanov/uah-core@v0.16.0`, the [probe](wake_test.go.txt) ran each combination five times in disposable homes. All 30 passed. Median elapsed times cover the second command from process start through exit, including a loopback model response and writes. The files were warm after verification.

| Host | Plain | Compressed events | Compressed events and journal |
| --- | ---: | ---: | ---: |
| `uah exec` | 43.0 ms | 42.9 ms | 43.3 ms |
| `uagent` with `uah-core-runner` | 39.4 ms | 39.3 ms | 39.8 ms |

- Each fixture had one earlier turn with a deliberately repetitive answer. Each log went from 60 KiB allocated to 4 KiB when compressed. The next append cleared `UF_COMPRESSED` on the journal, which then used 64 KiB in UAH and 60 KiB in standalone. The old event log retained its original bytes in 4 KiB. See `wake_test.go.txt:108–155,169–187`.
- Session listings and loaded run records matched. For the interactive picker check, the UAH fixture labels its exec sidecar as interactive, discards its temporary `uah.db` and calls `store.Picker`. The index rebuilt and the session appeared. See `wake_test.go.txt:82–102,140–153`, `internal/store/query.go:115` and `internal/session/history.go:206`.
- Both hosts sent the previous question, full answer and follow-up. UAH also sent the exact stored PNG data URL. During the resumed request a competing `harness.LockSession` returned busy in both hosts. See `wake_test.go.txt:64–83,157–187` and core `run/harness/lock.go:11–37`.

These small warm trials check compatibility. They cannot establish a cold-start latency bound, safety for uncoordinated writers or a typical compression ratio. Only the test process runs with the race detector. The CLI children are regular builds.

## Interaction with historical cleanup

**If the user chooses both, clean first.** On `uah@1eaf6b95` (201) with `uah-core@1eaf14fd` (199), all six combinations passed once more. A [test-only change](prune.patch.txt) compressed the event log after seeding the old usage shape in `cmd/uah/sessionsprune_test.go:218`. Preview left it compressed. Removing 36 logical bytes from that event file replaced it with a plain copy and increased its allocation from **4 KiB to 60 KiB**. A repeat removed nothing. Statistics and continuation still passed. The command counts bytes in the selected fields. See `internal/session/usagerewrite.go:170–185` on 201.

Compression should retain all fields. A future preview should distinguish logical bytes removed from allocated disk space saved. Require a separate choice for any usage deletion.

## Repeat offline

Use a macOS APFS scratch volume, the pinned dependencies already in the Go cache and the checkout containing this note. The harness sets a private home and a local provider. The wake fixture verifies bytes, the compression flag and allocated blocks before replacing either log. An unsupported copy fails the check. The printed job directory is disposable after the run.

```sh
(
  set -eu
  files="$PWD/docs/ledger/203-idle-compression"
  job=$(rtk proxy mktemp -d /private/tmp/uah-203-wake.XXXXXXXX)
  rtk proxy echo "$job"
  rtk proxy mkdir "$job/host" "$job/bin"
  rtk proxy git archive 1eafa4ff | rtk proxy tar -x -C "$job/host"
  rtk proxy cp "$files/wake_test.go.txt" "$job/host/cmd/uah/idle203_test.go"
  export GOPROXY=off GOWORK=off SHELL=/bin/bash GOMAXPROCS=3
  rtk proxy go -C "$job/host" build -mod=readonly -p 3 -o "$job/bin/" \
    github.com/viktordanov/uah-core/cmd/uagent github.com/viktordanov/uah-core/cmd/uah-core-runner
  rtk proxy go -C "$job/host" test -mod=readonly -p 3 -race -count=5 -v \
    -run '^TestIdle203Wake$' ./cmd/uah -args -runner-dir="$job/bin"
)
```

For the additional cleanup check use `1eaf6b95` in place of `1eafa4ff`, `-count=1` and `-run '^Test(Idle203Wake|SessionsPruneUsageItems)$'`. With the sibling core checkout present, insert these commands immediately before the build inside the same subshell.

```sh
  rtk proxy mkdir "$job/core"
  rtk proxy git -C ../uah-core archive 1eaf14fd | rtk proxy tar -x -C "$job/core"
  rtk proxy go -C "$job/host" mod edit -replace=github.com/viktordanov/uah-core=../core
  rtk proxy git -C "$job/host" apply --unidiff-zero "$files/prune.patch.txt"
```
