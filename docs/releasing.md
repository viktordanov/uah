# Release uah

When the runtime changes, release uah-core and test uah against its published tag. Push `main` first and tag the exact commit that passes hosted checks.

Use a clean release worktree. Leave other sessions and their untracked files in place. Confirm the scope, versions and starting commits with the owner. Preparation is local. Get release approval before pushing.

| When | Work that can overlap |
| --- | --- |
| While changes land | Draft the notes, refresh minor release artwork and check whether uah-core needs a tag. |
| During library CI | Finish the application diff and collect benchmark evidence. Wait for the public module before pinning. |
| During main CI and archive builds | Check the tap and AUR checkouts and copy both recipes to scratch. |
| After verifying the release | Use the same four archives for Homebrew and AUR. Run the package checks independently. |

Stop and report a failed check. Get approval for a fix, then repeat the checks on the corrected commit. Rerun a hosted job only once and only for a documented infrastructure failure. Never move a published tag. A code fix after tagging needs an approved patch release.

## Release checklist

The lead maintains the release draft on main. Keep implementation and pin changes in [isolated worktrees](ledger/AGENT-RULES.md#checkouts-and-records). Copy this template to `docs/ledger/RELEASE-X.Y.md` for `vX.Y.Z`, including a patch release. Replace the version placeholders and write the public text below the marker. Finish edits to the tracked draft before testing the candidate. Keep later checkmarks, timings and run links in a scratch copy so progress updates never change the tested commit.

```markdown
# uah vX.Y.Z · release draft

- [ ] Scope and library pins confirmed. Record the previous tag and any exclusions.
- [ ] Changelog, measurements and title checked against the final diff.
- [ ] Candidate commit recorded. Preflight, build, tests, lint, Memoria and host archive passed.
- [ ] Publication approved. Main CI and documentation passed on that commit. Check agentbench if triggered.
- [ ] Tag and release body verified. All four archives and checksums verified.
- [ ] Homebrew tested and published. AUR built and staged. Record signing status separately.
- [ ] Ledger updated, draft links replaced, draft removed and scratch cleaned.

<!-- release-notes -->

## Changes

- **Describe what changed for the user.** Add a short example where useful.

**Full Changelog** [vPREVIOUS...vX.Y.Z](https://github.com/viktordanov/uah/compare/vPREVIOUS...vX.Y.Z)
```

### Write the notes and refresh the title

Use the previous release’s sections. Compare against the last shipped tag, remove anything already released and explain new defaults. Name the builds and fixtures behind performance numbers. Link to evidence that will survive removal of the draft.

For each repository set `version` without the leading `v`, `tag="v$version"` and `notes` to its own public notes file. Use [the job’s scratch directory and build caches](agents/review-and-build.md#keep-the-build-cache-for-one-job) through publication. Start with fresh notes and package output for each candidate. Run commands from the corresponding repository root.

For a minor release, update the version in [title.html](assets/title.html). Check the [model](../internal/app/catalog_defaults.go) and [effort](../internal/app/resolve.go). Render and measure it from the repository root on macOS.

```sh
"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome" --headless=new --disable-gpu \
  --user-data-dir="$S/title-profile" --hide-scrollbars --force-device-scale-factor=2 --window-size=1130,961 \
  --default-background-color=00000000 --screenshot="$S/title.png" "file://$PWD/docs/assets/title.html"
sips -g pixelWidth -g pixelHeight "$S/title.png"
```

Check for 2260 × 1922 pixels. Inspect the version, footer and edges before copying the file to `docs/assets/uah.png`.

## 1. Release changed libraries

Release uah-core first when uah needs unpublished runtime changes. The supervisor and runner now share that tag. A pre-1.0 feature bumps the minor version. Start from a clean `main`, fetch, verify `origin/main` and merge the approved branch with `--ff-only`.

The [legacy uagent module](https://github.com/viktordanov/uagent) stops at v0.10.1. Since [uah-core v0.14.0](https://github.com/viktordanov/uah-core/releases/tag/v0.14.0), both binaries ship from the same commit.

1. In [uah-core](https://github.com/viktordanov/uah-core), run `make test check build openai-check`. If there is a documentation workflow, use its pinned version for the local check.
2. Push `main` and wait for CI and any documentation checks. Tag the tested commit on `main` and push the annotated tag.
3. **Let the Release workflow publish.** Creating the release by hand blocks the upload. Check `SHA256SUMS` and all four archives for `uah-core-runner`, `uagent`, `LICENSE`, `LICENSE-uagent` and `NOTICE-uagent`. Use `gh release edit` to replace the notes and verify the published text.

Set `module=github.com/viktordanov/uah-core`. Check the published tag from an empty directory to exclude local replacements. A new tag can take a few minutes to reach the proxy.

```sh
GOWORK=off GOPROXY=https://proxy.golang.org GOFLAGS=-mod=mod go list -m "$module@$tag"
```

## 2. Pin and test

Keep the disposable home and build cache outside `/tmp` and the workspace. Sandbox tests need a directory they cannot write to. Use a separate, canonical `TMPDIR`. Keep `node` on the isolated `PATH` for the [agentbench checks](../tools/agentbench/bench/dry_internal_test.go). The `node-fix-module` and `fullstack-go-js` fixtures run `node --test`.

In uah, set `module=github.com/viktordanov/uah-core`. Remove the local replacement with `go mod edit -dropreplace "$module"`. With `GOWORK=off`, run `go get "$module@$tag"` for the exact core release, then `go mod tidy`. Account for every change in `go.mod` and `go.sum`. Leave no `replace` lines. Confirm `go list -m all` has no separate `github.com/viktordanov/uagent` dependency.

For changed pins, verify them in a fresh clone outside `/tmp`, away from sibling libraries and any parent `go.work`. The sandbox fixture needs the checkout and `/tmp` to be separate roots. The agentbench services can discover an enclosing Go workspace. Copy in the proposed pins and checksums. Run `go build ./...` and `go test ./...` there with `GOWORK=off GOFLAGS=-mod=readonly`.

Commit the final pins, notes and any title updates with their [Memoria reviews](documentation/memoria.md#review-loop). If the pins are unchanged, go straight from preparing the release to checking the completed candidate.

## 3. Check the release candidate

Set `version` back to the application release. [Preflight](../scripts/release-check.sh) reads local Git refs, the module, the minor version title and the committed draft. Fetch first so it can check both main branches and the previous tag. It prints the candidate commit and required workflows to stderr. Only `--notes` emits the public text on stdout.

```sh
git fetch origin --tags
git status -sb
tag="v${version:?set the uah version without v}"
candidate=$(git rev-parse HEAD)
notes="${S:?set the scratch path}/$tag-$candidate.md"
scripts/release-check.sh "$version" --notes > "$notes"
```

Review the extracted text. Use the same [integration checks](agents/changes.md#finish-and-hand-off) for the release, including affected benchmarks. Record each result once for that commit, command and environment. Repeat on a new commit. Run the commands in a dedicated shell.

```sh
export GOWORK=off GOFLAGS=-mod=readonly
go build ./...
go test -race -count=1 ./...
golangci-lint run ./...
GOOS=linux golangci-lint run ./...
scripts/memoria-pin check
git merge-tree --write-tree main "$candidate"
```

## 4. Test the archives

Build from this checkout with the host’s tar. Check the host archive in a fresh directory. Only published archives supply package hashes.

```sh
scripts/package-release.sh --version "$version" --output "$S/dist"
```

Unpack the archive for the host and run its `uah --version`. Expect `uah version v$version`.

## 5. Publish main, then the tag

Fetch again and run `scripts/release-check.sh "$version"`. Match its commit with `$candidate`. Fast-forward a clean `main` to that exact commit and push only `main`. Match the branch **and commit** in `gh run list`. Wait for **CI** and **Memoria documentation** with `gh run watch "$id" --exit-status`. Watch **agentbench tasks** too if its workflow or `tools/agentbench/` changed in the push.

After the checks pass, verify that both main refs still point to the tested commit. Tag the recorded commit explicitly.

```sh
git fetch origin --tags &&
  test "$(git rev-parse refs/heads/main)" = "$candidate" &&
  test "$(git rev-parse refs/remotes/origin/main)" = "$candidate" &&
  git tag -a "$tag" "$candidate" -m "uah $tag" &&
  git push origin "$tag"
```

Poll `gh run list --branch "$tag" --workflow "Release assets"` until the run appears. Let the workflow create the release. Wait for the assets and the tag’s Memoria run. Replace the generated text with the reviewed body and verify it on GitHub before updating either package.

```sh
test -s "$notes" && gh release edit "$tag" --notes-file "$notes"
gh release view "$tag" --json tagName,body,assets
```

## 6. Verify packages and report

Follow [Homebrew and AUR](releasing-packages.md). Verify all four published archives by filename. Audit, upgrade and test Homebrew before pushing the tap. Leave only `PKGBUILD` and `.SRCINFO` staged on `minima` for the owner to sign.

After verifying the tag, published notes and archives, replace links to the draft with the release URL and delete the draft in the ledger follow-up. Check `git grep -F "RELEASE-${version%.*}.md" -- '*.md'` for remaining references. Keep measurements and reproduction steps with their [design study](design/performance.md). Link to the public result from the relevant ledger outcome. Review Memoria again. Remove owned scratch and accepted worktrees when they are no longer in use.

Record the tags, commits, release links, workflow IDs and reruns, proxy and checksum results, measurements, package status, signing commands, gaps and local-only commits in the handoff. See [past release evidence](releases.md) for examples. Include elapsed time for local checks, CI, packaging and distribution so the next release can target the longest wait.
