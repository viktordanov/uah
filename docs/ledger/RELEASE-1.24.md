# uah v1.24.5 · release draft

- [x] Start at v1.24.4. Include 205 and 206. Keep uah-core v0.16.1 and the existing title.
- [x] Check the changelog and the synthetic preview against the final diff.
- [x] The owner approved release on 2026-12-22.
- [ ] Record the candidate. Verify preflight, build, tests, lint, Memoria and host archive.
- [ ] Check main CI and documentation on that commit. Check agentbench if triggered.
- [ ] Verify the tag, published notes, four archives and checksums.
- [ ] Publish the tested Homebrew formula and stage AUR for the owner's signature.
- [ ] Record the release, retire the draft and clean owned scratch.

<!-- release-notes -->

## Sessions

- **Preview historical usage cleanup at a glance.** `uah sessions prune --usage-items --dry-run` shows potential savings, log counts and what stays. The [10,200-log test](https://github.com/viktordanov/uah/blob/v1.24.5/cmd/uah/usageprune_internal_test.go) fits in six lines at 80 columns. Add `--details` for paths and skip reasons or `--bytes` for exact savings.
- **Confirm before changing files.** In a terminal, omit `--dry-run` to preview and confirm. Enter cancels. UAH rechecks the files and their session owners after you confirm. Cleanup removes only repeated per-item token counts from older logs. Messages, commands, summaries, token totals and tool estimates stay intact. UAH stopped recording these counts in v1.24.4, so cleanup is usually a one-time step.
- **Keep scripts predictable.** With redirected input or output, or with `--json`, usage cleanup previews without prompting unless you explicitly pass `--delete`. [Cache and scratch cleanup](https://github.com/viktordanov/uah/blob/v1.24.5/docs/guide.md#54-list-search-and-delete-sessions) are unchanged.

## Settings

- **See several `/config` changes on one line.** Consecutive saves in one visit fold into a summary such as `▸ 3 config changes · Mouse ×2, Web search`. Click it after closing the panel or press `Ctrl+T` to see each change in order. Failed saves, overrides and settings that have to wait for the next run stay visible.

**Full Changelog** [v1.24.4...v1.24.5](https://github.com/viktordanov/uah/compare/v1.24.4...v1.24.5)
