# uah v1.24.4 · release draft

- [x] Start at v1.24.3. Include 198–201 and 204. Keep team coordination and compression as research.
- [x] Verified uah-core v0.16.1 at `1eaf14fd` and the public module pin.
- [x] Check the changelog and measurements against the final diff. The title stays at v1.24.0.
- [ ] Record the candidate. Verify preflight, build, tests, lint, Memoria and host archive.
- [x] The owner approved the patch release on 2026-12-22.
- [ ] Verify main CI and documentation on that commit. Check agentbench if triggered.
- [ ] Verify the tag, release body and all four archives and checksums.
- [ ] Publish the tested Homebrew formula and stage AUR for the owner's signature.
- [ ] Record the release, retire the draft and clean owned scratch.

<!-- release-notes -->

## Sessions

- **See which worktrees kept write access.** On resume, one expandable summary counts the grants UAH kept and the ones it could no longer restore. A warning previews up to two affected worktree names. Click the summary or press `Ctrl+T` for every path and outcome. At 80 columns, two [sample resumes](https://github.com/viktordanov/uah/blob/v1.24.4/docs/ledger/204-group-notices/research.md#reproduce-the-check) went from 14 and 22 rows to two each.
- **Read context changes together.** Consecutive workspace, permission and instruction updates share a separate summary. Expand it to see each topic and its size. The instruction text stays hidden.
- **Keep new logs small.** [uah-core v0.16.1](https://github.com/viktordanov/uah-core/releases/tag/v0.16.1) stops saving a repeated per-item usage map on every turn. In a synthetic Codex session with four more context items per turn, the combined logs at 128 turns fell from 13.60 MB to 325 kB. Token totals and tool estimates are preserved. [Issue #26](https://github.com/viktordanov/uah/issues/26)
- **Reclaim space in older histories.** Run `uah sessions prune --usage-items --bytes` for a read-only estimate. Add `--delete` to permanently remove those per-item maps from eligible closed histories. Messages, run summaries and token totals stay intact. A [synthetic trial](https://github.com/viktordanov/uah/blob/v1.24.4/docs/ledger/201-usage-prune/verification.md#measurements) reclaimed 371,902,186 bytes on the first pass and zero on the second.

## Tools and instructions

- **Sign back into MCP without restarting UAH.** Run `uah mcp login <name>` in another terminal. Check `/mcp` or make a fresh request to an available tool. UAH never automatically repeats a rejected call. Newly discovered tools become available on the next run.
- **Choose how diagrams look.** The default prompt follows your requested format and visualization preferences in skills and project instructions. It supports Unicode box drawing and keeps plain ASCII for compatibility.

## Contributing

- **Share work in progress.** The [contributor guide](https://github.com/viktordanov/uah/blob/v1.24.4/CONTRIBUTING.md) and pull request template make room for unfinished work. Ready pull requests include the checks run and any help needed.

**Full Changelog** [v1.24.3...v1.24.4](https://github.com/viktordanov/uah/compare/v1.24.3...v1.24.4)
