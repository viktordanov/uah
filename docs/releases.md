# Release evidence

Use the [release guide](releasing.md) for the next release and [performance evidence](design/performance.md) for matched inputs. This archive records verified tags, checks and exceptions. The complete historical handoffs, including timings and P17–P19 branch details, are in `git show 1eafdb0e:docs/ledger/LEDGER.md`.

1. [Shared runtime and performance](#release-v1247)
2. [Computer Use](#release-v1233)
3. [Checkpoint resume and compact output](#release-v1222)

The handoffs record archive checksums, Homebrew audit and x86-64 Arch builds. A staged AUR change alone gave no proof of publication. Read the dated AUR check under v1.24.3.

## Release v1.24.7

[Notes](https://github.com/viktordanov/uah/releases/tag/v1.24.7) · [1eaff890](https://github.com/viktordanov/uah/commit/1eaff89048a3e6be147ede99fe39a36d17ef36c6) · [CI](https://github.com/viktordanov/uah/actions/runs/51820108562) · [Main Memoria](https://github.com/viktordanov/uah/actions/runs/51820108439) · [Assets](https://github.com/viktordanov/uah/actions/runs/51820858836) · [Tag Memoria](https://github.com/viktordanov/uah/actions/runs/51820858854) · [Homebrew](https://github.com/viktordanov/homebrew-tap/commit/1eaf82e6764283812a73fcf904d5698512f5d355)

The packaged Mac arm64 binary passed 16 completion cases in each of Fish, Bash and Zsh. `uah sessions prune --` went from 40 flags to 12, and `--scratch --` from 40 to eight. The [command tree test](../cmd/uah/completion_internal_test.go) checks the scope of future commands. The [CLI tests](../cmd/uah/completion_test.go) cover conflicts and the three review fixes in `1eaf3a9a`, including repeated flags, empty values and single-dash names. The uah-core pin stayed at v0.16.1.

Local checks took 3 min 30 s. The build, uncached race suite (60 packages), native and Linux lint and Memoria (45 documents) passed. Building all four archives and checking the host version took 1 min 14 s in parallel. Hosted CI took 5 min 45 s. The archive workflow took 3 min 55 s. All four hosted workflows passed on the first attempt.

The published notes, four checksums and eight GitHub digests matched. Distribution took 1 min 10 s. Homebrew passed strict audit, upgrade, test and version checks. Arch built `uah-bin 1.24.7-1` on x86-64. The extra archive check initially assumed `.zst`. A second build used `makepkg --packagelist` to locate the `.xz` archive with the same recipe. Fish on `minima` returned the expected counts for five cases using the extracted package. Only `PKGBUILD` and `.SRCINFO` were staged for the [owner’s signed push](releasing-packages.md#3-build-on-arch-and-hand-off-the-signed-aur-push). AUR publication was pending at handoff.

## Release v1.24.6

[Notes](https://github.com/viktordanov/uah/releases/tag/v1.24.6) · [1eaf532d](https://github.com/viktordanov/uah/commit/1eaf532d51af49579b28f589b8876b36b8b6b988) · [CI](https://github.com/viktordanov/uah/actions/runs/51210352831) · [Main Memoria](https://github.com/viktordanov/uah/actions/runs/51210353288) · [Assets](https://github.com/viktordanov/uah/actions/runs/51211367350) · [Tag Memoria](https://github.com/viktordanov/uah/actions/runs/51211367545) · [Homebrew](https://github.com/viktordanov/homebrew-tap/commit/1eafd1ba85c936ebf90170d68bf84b4cc3f81373)

With 200 skipped directories, the packaged Mac arm64 binary reduced output from 202 lines in v1.24.5 to two for caches and three for scratch. JSON matched byte for byte for all three targets. [Regression tests](../cmd/uah/usageprune_internal_test.go) cover 10,201 entries and an eight-line preview with a budget warning. One scoped review caught hidden partial deletions, unqualified size estimates and a misleading filter error. All three corrections in `1eaf30fa` passed [synthetic checks](https://github.com/viktordanov/uah/blob/v1.24.6/docs/ledger/LEDGER.md#207--compact-every-session-prune-display). The uah-core pin stayed at v0.16.1.

The candidate build, full race suite (60 packages), native and Linux lint and Memoria (45 documents) passed. Local checks took 4 min 5 s, including 1 min 37 s for four archives and the host smoke test in parallel. Hosted CI took 5 min 32 s and packaging took 3 min 16 s. All four release workflows passed on the first attempt.

The public changelog matched the draft. All four archive checksums and all eight GitHub digests matched. Distribution took 43 s. Homebrew passed strict audit, upgrade, test and version checks. Arch built `uah-bin 1.24.6-1` on x86-64 with version and shell completion checks. The upstream AUR checkout had advanced to 1.24.5-1. Only `PKGBUILD` and `.SRCINFO` were staged on `minima` for the [owner’s signed push](releasing-packages.md#3-build-on-arch-and-hand-off-the-signed-aur-push). AUR publication was pending at handoff.

## Release v1.24.5

[Notes](https://github.com/viktordanov/uah/releases/tag/v1.24.5) · [1eaf911f](https://github.com/viktordanov/uah/commit/1eaf911f314756b5bd5754bff1248d38bb242044) · [CI](https://github.com/viktordanov/uah/actions/runs/51099516752) · [Main Memoria](https://github.com/viktordanov/uah/actions/runs/51099516890) · [Assets](https://github.com/viktordanov/uah/actions/runs/51101028522) · [Tag Memoria](https://github.com/viktordanov/uah/actions/runs/51101030524) · [Homebrew](https://github.com/viktordanov/homebrew-tap/commit/1eafffe145b4f9f150b0287c138e0b0b5a433b20)

The [synthetic cleanup preview](../cmd/uah/usageprune_internal_test.go) fits 10,200 logs in six lines at 80 columns. [Grouped settings](guide.md#15-config-and-uah-config) expand in save order. The uah-core pin stayed at v0.16.1.

Local checks took 7 min 27 s, including 57 s for four archives and the host check. The first race run timed out in `TestTUI_DiffAndReviewMenu`. Its wait for `release` could match the temporary directory shown before the menu. With a neutral `TMPDIR`, eight repeats and the full race suite (60 packages) passed on the same commit. Build, native and Linux lint and Memoria (45 documents) passed. Hosted CI took 6 min 5 s and packaging took 4 min 6 s. All four hosted workflows passed on the first attempt.

The published notes matched the draft. Distribution took 3 min 29 s. All four archive checksums matched. Homebrew passed strict audit, upgrade, test and version checks. Arch built `uah-bin 1.24.5-1` on x86-64 and passed version and completion checks. The previous unsigned v1.24.4 patch was backed up on `minima`. Only `PKGBUILD` and `.SRCINFO` were staged for the [owner’s signed push](releasing-packages.md#3-build-on-arch-and-hand-off-the-signed-aur-push). AUR publication was pending at handoff.

## Release v1.24.4

[Notes](https://github.com/viktordanov/uah/releases/tag/v1.24.4) · [1eaf01f2](https://github.com/viktordanov/uah/commit/1eaf01f2403c593a037e3b6d22db2601ef2dadf6) · [CI](https://github.com/viktordanov/uah/actions/runs/51022623828) · [Main Memoria](https://github.com/viktordanov/uah/actions/runs/51022624270) · [Assets](https://github.com/viktordanov/uah/actions/runs/51023981875) · [Tag Memoria](https://github.com/viktordanov/uah/actions/runs/51023981865) · [Homebrew](https://github.com/viktordanov/homebrew-tap/commit/1eafeb6805ba3fd5db55b25800d2421306e78795)

[Core v0.16.1](https://github.com/viktordanov/uah-core/releases/tag/v0.16.1) at [1eaf14fd](https://github.com/viktordanov/uah-core/commit/1eaf14fd441ccde4189943a735b0a010d5bf6bdf) fixes new writes for [#26](https://github.com/viktordanov/uah/issues/26). Local race tests, vet, formatting and builds took 43 s. The OpenAI generator check passed with module downloads enabled. [Core CI](https://github.com/viktordanov/uah-core/actions/runs/50959680218) took 2 min 6 s and [assets](https://github.com/viktordanov/uah-core/actions/runs/50960146228) took 3 min 5 s. The public Go proxy matched the tag and the [pinned checksum](../go.sum). A clean UAH checkout built and passed 60 packages with the published module.

[Matched inputs](design/performance.md#release-comparisons) cover log growth, explicit cleanup and [resume groups](design/204-group-notices/research.md#reproduce-the-check). Scoped review caught stale directory instructions after prompt rewind. Direct and queued cases failed before the fixes and passed afterward. Final local build, race tests (60 packages), both lints and Memoria (45 documents) took 3 min 12 s. Four local archives and the host version check took 50 s. Hosted CI took 6 min 17 s and archives took 3 min 13 s. All release workflows passed on the first attempt.

Earlier integration runs each saw one cache assertion fail, `TestPruneCachesExecutableHit` and `TestPruneCachesSidecarWriteDuringRemoval/child_lock`. Both passed 100 repeats and eight group runs on the baseline and merged tree. The cause remains unverified. [Integration record](https://github.com/viktordanov/uah/blob/v1.24.4/docs/ledger/LEDGER.md#201--reclaim-historical-usage-space).

Both published changelogs matched the reviewed text. All four checksums passed for each release. UAH distribution from download through the last package check and tap push took 1 min 9 s. Homebrew passed strict audit, upgrade and test with formula-only trust in a temporary configuration. Arch built `uah-bin 1.24.4-1` on x86-64, including version and shell completions. Only `PKGBUILD` and `.SRCINFO` were staged on `minima` for the [owner’s signed push](releasing-packages.md#3-build-on-arch-and-hand-off-the-signed-aur-push). AUR publication was unverified at handoff.

## Release v1.24.3

[Notes](https://github.com/viktordanov/uah/releases/tag/v1.24.3) · [1eafe3d1](https://github.com/viktordanov/uah/commit/1eafe3d1c9859e4ab12867ed082fb15f167059c5) · [CI](https://github.com/viktordanov/uah/actions/runs/50403880686) · [Main Memoria](https://github.com/viktordanov/uah/actions/runs/50403880724) · [Assets](https://github.com/viktordanov/uah/actions/runs/50404792249) · [Tag Memoria](https://github.com/viktordanov/uah/actions/runs/50404792230) · [Homebrew](https://github.com/viktordanov/homebrew-tap/commit/1eafb9143df77da4f940bbf65067e7c4772be619)

[P20](design/P20-baseline/README.md#release-v1243-compared-with-the-baseline) compares `1eaf6ffe` and `1eaf969f`. Core [v0.16.0](https://github.com/viktordanov/uah-core/releases/tag/v0.16.0) is `1eafb929`. The paired run took 6 min 37 s. Local build, uncached race suite and checks took 3 min 5 s, hosted CI 5 min 44 s, archive workflow 2 min 51 s and distribution 2 min 45 s. The proxy matched the tag and all four archives passed digest checks. Homebrew passed audit, upgrade and test. Arch built on x86-64. The [AUR listing](https://aur.archlinux.org/packages/uah-bin) reported `1.24.3-1` on 2026-12-20, superseding all earlier signing handoffs.

## Release v1.24.2

[Notes](https://github.com/viktordanov/uah/releases/tag/v1.24.2) · [1eafb89e](https://github.com/viktordanov/uah/commit/1eafb89ed82b49d1c435f1f794ffb69a6305ca43) · [CI](https://github.com/viktordanov/uah/actions/runs/50361596938) · [Main Memoria](https://github.com/viktordanov/uah/actions/runs/50361597038) · [Assets](https://github.com/viktordanov/uah/actions/runs/50362514287) · [Tag Memoria](https://github.com/viktordanov/uah/actions/runs/50362514400) · [Homebrew](https://github.com/viktordanov/homebrew-tap/commit/1eaf403d80dfb9e339a9819edae864f71a3e6f74)

The [P17](design/P17-resume/README.md) → [P18](design/P18-workers/README.md) → [P19](design/P19-storage/README.md) integration used [core v0.15.2](https://github.com/viktordanov/uah-core/releases/tag/v0.15.2) (`1eaf1fa`, [CI](https://github.com/viktordanov/uah-core/actions/runs/50356627636), [archives](https://github.com/viktordanov/uah-core/actions/runs/50357143495)). [Linux CI](https://github.com/viktordanov/uah/actions/runs/50359193484/job/155356488678) caught an immediate second prune blocked by a retained descriptor. Explicit lock release passed five race-enabled runs and fresh CI. The clean clone took 3 min 10 s, release checks 3 min 57 s, hosted CI 4 min 38 s, archives 3 min 17 s and distribution 1 min 39 s. Both proxy checks and eight archive digests passed.

## Release v1.24.1

[Notes](https://github.com/viktordanov/uah/releases/tag/v1.24.1) · [1eaffb09](https://github.com/viktordanov/uah/commit/1eaffb092b175a32f7fa58ed4edeb7cb69676684) · [CI](https://github.com/viktordanov/uah/actions/runs/50194738971) · [Main Memoria](https://github.com/viktordanov/uah/actions/runs/50195563724) · [Assets](https://github.com/viktordanov/uah/actions/runs/50194738920) · [Tag Memoria](https://github.com/viktordanov/uah/actions/runs/50195563619) · [Homebrew](https://github.com/viktordanov/homebrew-tap/commit/1eaf6be9b56cc4641cd0efa9cef09437f2bd3624)

The [Computer Use prompt change](https://github.com/viktordanov/uah/commit/1eaf155334a85b1282c8c7ecdef82a7e41fa5d70) retained approval rules and core v0.14.0. A simulated desktop exercised four inspections with one script review and one app prompt. Refusal and mismatch stopped the run. The local race suite took 3 min 44 s, hosted CI 4 min 46 s, archives 2 min 53 s and distribution 1 min 56 s.

## Release v1.24.0

[Notes](https://github.com/viktordanov/uah/releases/tag/v1.24.0) · [1eaf6b73](https://github.com/viktordanov/uah/commit/1eaf6b73283f2769ffaa4fc8772558fdfd83a192)

[Release checks and timings](design/192-runtime-integration/release-checks.md#application-release) include the library and application workflow IDs, packaging, recovery test correction and archive notice. [196](design/196-runtime/README.md) consolidated the supervisor into core v0.14.0. [189](design/189-mcp-upgrade/README.md) shipped selective discovery. [Matched final samples](design/192-runtime-integration/release-checks.md#final-comparison-with-v1233) include PRs #19–21.

## Release v1.23.3

[Notes](https://github.com/viktordanov/uah/releases/tag/v1.23.3) · [1eaf6ca2](https://github.com/viktordanov/uah/commit/1eaf6ca26451651918c9e21a07a857e32be75fbb) · [CI](https://github.com/viktordanov/uah/actions/runs/49923814253) · [Main Memoria](https://github.com/viktordanov/uah/actions/runs/49923814597) · [Assets](https://github.com/viktordanov/uah/actions/runs/49924896860) · [Tag Memoria](https://github.com/viktordanov/uah/actions/runs/49924896814) · [Homebrew](https://github.com/viktordanov/homebrew-tap/commit/1eafb91731fe096ec948db6058c558ca64ab1bad)

[PR #17](https://github.com/viktordanov/uah/pull/17) added foreground desktop scripting. [PR #18](https://github.com/viktordanov/uah/pull/18) limited retry after an idle reset to reads. Use a Go cache outside `/tmp` for the macOS sandbox fixture. The packaging rehearsal used native tar.

## Release v1.23.2

[Notes](https://github.com/viktordanov/uah/releases/tag/v1.23.2) · [1eafb84f](https://github.com/viktordanov/uah/commit/1eafb84fcfc8a50373e57a3de80e969fbec6207c) · [CI](https://github.com/viktordanov/uah/actions/runs/49813808908) · [Main Memoria](https://github.com/viktordanov/uah/actions/runs/49813809346) · [Assets](https://github.com/viktordanov/uah/actions/runs/49815009449) · [Tag Memoria](https://github.com/viktordanov/uah/actions/runs/49815009482) · [Homebrew](https://github.com/viktordanov/homebrew-tap/commit/1eaf43fc7226e51956412bf8d57474c77bf45d36)

Clickable tool groups and the new-settings notice were checked in an isolated scripted terminal. This restored spacing after updates.

## Release v1.23.1

[Notes](https://github.com/viktordanov/uah/releases/tag/v1.23.1) · [1eafc6c7](https://github.com/viktordanov/uah/commit/1eafc6c77ae4244ba743ce9e3538e43208011a32) · [CI](https://github.com/viktordanov/uah/actions/runs/49797768849) · [Main Memoria](https://github.com/viktordanov/uah/actions/runs/49797768904) · [Assets](https://github.com/viktordanov/uah/actions/runs/49798697681) · [Tag Memoria](https://github.com/viktordanov/uah/actions/runs/49798697797) · [Homebrew](https://github.com/viktordanov/homebrew-tap/commit/1eaf81ea14758b7282e5076d2e42ce713a91adcc)

[PR #16](https://github.com/viktordanov/uah/pull/16) isolated saved desktop approvals. One earlier PR job timed out in `TestSession_SteerQueued` and passed on rerun. Main and tag checks passed first time.

## Release v1.23.0

[Notes](https://github.com/viktordanov/uah/releases/tag/v1.23.0) · [1eaf7638](https://github.com/viktordanov/uah/commit/1eaf76382cae1a66baf74a17a9ae543225b5924d) · [CI](https://github.com/viktordanov/uah/actions/runs/49616379122) · [Main Memoria](https://github.com/viktordanov/uah/actions/runs/49616379105) · [Assets](https://github.com/viktordanov/uah/actions/runs/49617445284) · [Tag Memoria](https://github.com/viktordanov/uah/actions/runs/49617445027) · [Homebrew](https://github.com/viktordanov/homebrew-tap/commit/1eaf1eecc667709afea9dbd2e50790dad3df4c8f)

[PR #15](https://github.com/viktordanov/uah/pull/15) introduced opt-in Computer Use. Canonicalizing `TMPDIR` avoided nine path-test failures also present on main. The four targets cross-built. AUR `1eaf4b7`.

## Release v1.22.2

[Notes](https://github.com/viktordanov/uah/releases/tag/v1.22.2) · [1eaf825c](https://github.com/viktordanov/uah/commit/1eaf825cacc2994bc1b558ae56d7473498515c1e) · [CI](https://github.com/viktordanov/uah/actions/runs/49151774574) · [Main Memoria](https://github.com/viktordanov/uah/actions/runs/49151774569) · [Assets](https://github.com/viktordanov/uah/actions/runs/49152409645) · [Tag Memoria](https://github.com/viktordanov/uah/actions/runs/49152409642) · [Homebrew](https://github.com/viktordanov/homebrew-tap/commit/1eafa668b509f787b13dd4466541b94166e2e40e)

[PR #14](https://github.com/viktordanov/uah/pull/14) handled llama.cpp overflow during summaries and advisor calls. A 288,800-token request against a 102,400-token window reduced the estimated budget from 96,000 to 27,231 tokens. AUR `1eaf8a9`.

## Release v1.22.1

[Notes](https://github.com/viktordanov/uah/releases/tag/v1.22.1) · [1eaf7762](https://github.com/viktordanov/uah/commit/1eaf7762f27a8bda2134c9cd99499aa0bcb6f199) · [CI](https://github.com/viktordanov/uah/actions/runs/49136924356) · [Main Memoria](https://github.com/viktordanov/uah/actions/runs/49136924366) · [Assets](https://github.com/viktordanov/uah/actions/runs/49137485930) · [Tag Memoria](https://github.com/viktordanov/uah/actions/runs/49137485945) · [Homebrew](https://github.com/viktordanov/homebrew-tap/commit/1eaf937aa730a609c453f3d26e660e05e5527f83)

On 7,200 generated runs with a cold search index, the picker opened in 0.53 s versus 10.70 s. Review by ID took 0.72 s versus 10.28 s. Expansion retained all seven parallel commands. AUR `1eaf8a7b` superseded the v1.22.0 staging.

## Release v1.22.0

[Notes](https://github.com/viktordanov/uah/releases/tag/v1.22.0) · [1eafe685](https://github.com/viktordanov/uah/commit/1eafe685c3f8c08ede519417acde4b76b6bed298) · [CI](https://github.com/viktordanov/uah/actions/runs/49100283825) · [Main Memoria](https://github.com/viktordanov/uah/actions/runs/49100283840) · [Assets](https://github.com/viktordanov/uah/actions/runs/49100859963) · [Tag Memoria](https://github.com/viktordanov/uah/actions/runs/49100860028) · [Homebrew](https://github.com/viktordanov/homebrew-tap/commit/1eafc13241b1803ccee2688520fef081ee8ca1dc)

The [checkpoint comparison](design/state.md#checkpoint-resume) missed the 40 ms target with equivalent inputs. The owner accepted it. [Earlier CI](https://github.com/viktordanov/uah/actions/runs/49098504483) exposed a path-dependent wait fixture. [Tasks](https://github.com/viktordanov/uah/actions/runs/49098504454) and [Memoria](https://github.com/viktordanov/uah/actions/runs/49098504512) passed on `1eaf5d3b`. The corrected commit passed fresh CI.

| Release | Commit | Main | Tag |
| --- | --- | --- | --- |
| [uah-core v0.12.0](https://github.com/viktordanov/uah-core/releases/tag/v0.12.0) | [`1eaf140963fc`](https://github.com/viktordanov/uah-core/commit/1eaf140963fc6d7f414c486927c36ccb86fc79c3) | [CI 49095066847](https://github.com/viktordanov/uah-core/actions/runs/49095066847) | [Release 49095272243](https://github.com/viktordanov/uah-core/actions/runs/49095272243) |
| [uagent v0.10.0](https://github.com/viktordanov/uagent/releases/tag/v0.10.0) | [`1eaf7fe3347c`](https://github.com/viktordanov/uagent/commit/1eaf7fe3347c0c31319216f0e01b4df4176cfb03) | [CI 49095191202](https://github.com/viktordanov/uagent/actions/runs/49095191202) · [Memoria 49095191093](https://github.com/viktordanov/uagent/actions/runs/49095191093) | [Memoria 49095298668](https://github.com/viktordanov/uagent/actions/runs/49095298668) |
