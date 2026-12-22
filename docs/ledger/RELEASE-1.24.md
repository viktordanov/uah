# uah v1.24.6 · release draft

- [x] Start at v1.24.5. Include the remaining prune displays. Keep uah-core v0.16.1 and the existing title.
- [x] Compare terminal and redirected output for all three targets with synthetic sessions.
- [ ] Confirm publication approval and check the final diff and changelog.
- [ ] Record the candidate. Verify preflight, build, race suite, lint, Memoria and host archive.
- [ ] Check main CI and documentation on that commit. Check agentbench if triggered.
- [ ] Verify the tag, published notes, four archives and checksums.
- [ ] Publish the tested Homebrew formula and stage AUR for the owner's signature.
- [ ] Record the release, retire the draft and clean owned scratch.

<!-- release-notes -->

## Sessions

- **Preview cache and scratch cleanup at a glance.** `uah sessions prune --caches --dry-run` and `uah sessions prune --scratch --dry-run` now use the compact, colored summary introduced for `--usage-items`. See what would go, what stays and how much space you could reclaim. Budget warnings and interrupted cleanups stay visible.
- **See paths when you need them.** Add `--details` for the full listing with sizes and skip reasons. Run `uah sessions prune` alone for a short guide to the three targets. [Cleanup rules](https://github.com/viktordanov/uah/blob/v1.24.6/docs/guide.md#54-list-search-and-delete-sessions) and JSON reports are unchanged. Cache and scratch cleanup still require `--delete` to remove anything.

**Full Changelog** [v1.24.5...v1.24.6](https://github.com/viktordanov/uah/compare/v1.24.5...v1.24.6)
