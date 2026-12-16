# 192 · Runtime integration for v1.24

[Ledger item](../LEDGER.md#192--runtime-integration-for-v124) · [Track and worktree map](../RUNTIME-VIEW.md)

- [plan.md](plan.md) assigns responsibility across uah-core, uagent and UAH and sets the acceptance, release and cleanup sequence.
- [measurement.md](measurement.md) explains the starting snapshot, caveats, commands and matching final run.
- [main.json](main.json) records the local main control at `1eaf704c`.
- [start.json](start.json) records the combined UAH starting point at `1eaf9e32`. Compare the final build to this one.
- [repeat.json](repeat.json) preserves eight follow-up reports for the initial comparison alerts.
- [core.txt](core.txt) contains five observations for each of 12 uah-core v0.12.0 benchmark cases.
- [profile.txt](profile.txt) contains selected allocation samples for the large load, turn and fork workloads.

All measurements here use synthetic inputs. The final run belongs alongside this evidence after implementation.
