# 192 · Runtime integration for v1.24

[Ledger item](../LEDGER.md#192--runtime-integration-for-v124) · [Track and worktree map](../RUNTIME-VIEW.md)

- [release-checks.md](release-checks.md) records the library tags, pins and measurements behind [uah v1.24.0](https://github.com/viktordanov/uah/releases/tag/v1.24.0).
- [trial/release-core.csv](trial/release-core.csv) preserves five observations per case and tag for both core versions.
- [trial/release-scenarios.csv](trial/release-scenarios.csv) records three independent runs and eight groups sharing one synthetic history.
- [trial/release-workers.csv](trial/release-workers.csv) preserves the first comparison with v1.23.3. [trial/release-recheck.csv](trial/release-recheck.csv) repeats it after #19 and #20.
- [trial/release-final.csv](trial/release-final.csv) compares 16 workers at v1.23.3 and the final v1.24.0 commit, including #21 and uah-core v0.14.0.
- [P11](../../design/P11-many-instances/README.md) and [P13–P16](../../design/P16-scale/README.md) compare earlier stages with the combined build.
- [results.md](results.md) compares the original builds, including memory costs and limits.
- [handoff.md](handoff.md) lists offline release checks and explains how to rebuild the earlier P11 trial.
- [trial/method.md](trial/method.md) links the matched measurements and gives repeat instructions.
- [plan.md](plan.md) assigns responsibility across uah-core, uagent and UAH and sets the acceptance, release and cleanup sequence.
- [measurement.md](measurement.md) explains the starting snapshot, caveats, commands and matching final run.
- [main.json](main.json) records the local main control at `1eaf704c`.
- [start.json](start.json) records the combined UAH starting point at `1eaf9e32`. Compare the final build to this one.
- [repeat.json](repeat.json) preserves eight follow-up reports for the initial comparison alerts.
- [core.txt](core.txt) contains five observations for each of 12 uah-core v0.12.0 benchmark cases.
- [profile.txt](profile.txt) contains selected allocation samples for the large load, turn and fork workloads.

All measurements here use synthetic inputs. Each comparison names its own revisions.
