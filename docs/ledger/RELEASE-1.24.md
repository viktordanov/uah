# uah v1.24.1 · release draft

- [x] Scope confirmed from v1.24.0 through `1eaf1553`. Only Computer Use prompt guidance changes at runtime. The uah-core v0.14.0 pin and approval rules stay in place.
- [x] Changelog and title checked. This patch makes no performance claims and keeps the v1.24 artwork.
- [ ] Candidate commit recorded. Preflight, build, tests, lint, Memoria and host archive passed.
- [ ] Publication approved. Main CI and documentation passed on that commit. Check agentbench if triggered.
- [ ] Tag and release body verified. All four archives and checksums verified.
- [ ] Homebrew tested and published. AUR built and staged. Record signing status separately.
- [ ] Ledger updated, draft links replaced, draft removed and scratch cleaned.

<!-- release-notes -->

## Computer Use

- **Repeated tasks.** When desktop scripting is available, uah now guides the agent to verify one item before processing the rest in a single foreground script. It should check each result and stop if a target is ambiguous, a step fails or confirmation is needed.
- **Auto mode.** The reviewer now gets an explanation of the built-in `uah tool` bridge so it can assess what a script will do without trying to read the compiled uah binary as source code. It still checks wrappers and script files separately. App permissions and approval rules are unchanged.

**Full Changelog** [v1.24.0...v1.24.1](https://github.com/viktordanov/uah/compare/v1.24.0...v1.24.1)
