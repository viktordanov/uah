# uah v1.24.7 · release draft

- [x] Start at v1.24.6. Include the CLI completion fix. Keep uah-core v0.16.1 and the existing title.
- [x] Compare Fish, Bash and Zsh suggestions across 16 cases. Check the changelog against the final diff.
- [ ] Record the candidate. Verify preflight, build, race suite, lint, Memoria and host archive.
- [x] Publication approved for GitHub and Homebrew, with AUR staged for signing.
- [ ] Check main CI and documentation on that commit. Check agentbench if triggered.
- [ ] Verify the tag, published notes, four archives and checksums.
- [ ] Publish the tested Homebrew formula and stage AUR for the owner's signature.
- [ ] Record the release, retire the draft and clean owned scratch.

<!-- release-notes -->

## Shell completion

- **See options for the command you're typing.** `uah sessions prune --` now offers 12 flags instead of 40. After `--scratch`, the menu narrows to eight. Cache budgets and other cleanup targets drop out.
- **Keep useful suggestions as you type.** Used flags leave the menu. Repeatable flags such as `uah mcp add --env` stay available. Retype a flag or its alias to complete a replacement value.

Existing completion scripts pick up the change when you update uah.

**Full Changelog** [v1.24.6...v1.24.7](https://github.com/viktordanov/uah/compare/v1.24.6...v1.24.7)
