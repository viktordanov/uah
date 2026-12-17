# Release uah

<!-- memoria:export id="summary" -->
Publish any changed libraries and test uah against their release tags. Push `main` first and tag the exact commit that passes hosted checks.
<!-- /memoria:export -->

Confirm the approved versions and starting commits. For each repository set `version` without the leading `v`, `tag="v$version"` and `notes` to its notes file. Use an empty scratch directory `S` outside the checkout.

Stop and report a failed check. If a test fails before tagging, get approval for the fix, repeat the local checks and push the corrected commit to `main` for fresh CI. Rerun a hosted job only once and only for a documented infrastructure failure.

Never move a published tag. A code fix after tagging needs an approved patch release.

Before each Memoria command and commit, move untracked documentation folders such as `docs/assets/showcase/` to scratch. Restore them on exit.

## 1. Release changed libraries

Release a library only when uah needs unpublished changes. A feature bumps the minor version of either pre-1.0 library. Start from a clean `main`, fetch, verify `origin/main` and merge the approved branch with `--ff-only`.

| Repository | Before pushing main | After pushing the annotated tag |
| --- | --- | --- |
| [uah-core](https://github.com/viktordanov/uah-core) | `make test check`, then `make build` | **Let the Release workflow publish.** Check for four runner archives and `SHA256SUMS`, then use `gh release edit` to replace the notes. Creating the release by hand blocks the upload. |
| [uagent](https://github.com/viktordanov/uagent) | `go build ./...`, `go test -race ./...`, `golangci-lint run ./...` and `memoria check` | Create the release with `gh release create "$tag" --verify-tag --title "$tag" --notes-file "$notes"`. |

Push `main` and wait for CI. On uagent also wait for Memoria documentation. Tag the tested commit on `main` and push the annotated tag. After publication set `module` to the full path, e.g. `github.com/viktordanov/uah-core`. Check from an empty directory to exclude local replacements. A new tag can take a few minutes to reach the proxy.

```sh
GOWORK=off GOPROXY=https://proxy.golang.org GOFLAGS=-mod=mod go list -m "$module@$tag"
```

## 2. Pin and test

Keep the disposable home and build cache outside `/tmp` and the workspace. Sandbox tests need a directory they cannot write to. Use a separate, canonical `TMPDIR`.

Remove local replacements with `go mod edit -dropreplace "$module"`. With `GOWORK=off`, run `go get` for each exact version, then `go mod tidy`. Account for every change in `go.mod` and `go.sum`. Leave no `replace` lines.

Create the fresh clone outside `/tmp`, away from sibling libraries and any parent `go.work`. The sandbox fixture needs the checkout and `/tmp` to be separate roots. The agentbench services start with their own environment and can discover an enclosing Go workspace. Copy in any uncommitted pins and checksums. Run `go build ./...` and `go test ./...` with `GOWORK=off GOFLAGS=-mod=readonly`. Commit the pins, repeat the [integration checks](agents/changes.md) and affected benchmarks, then merge locally.

## 3. Check the release candidate

On the integration branch, fetch and verify `git merge-base --is-ancestor origin/main HEAD`. Review `git status -sb`. Packaging works with macOS's own tar; it uses GNU tar where there is one, as in CI.

```sh
go test -race -count=1 ./...
golangci-lint run ./...
GOOS=linux golangci-lint run ./...
scripts/memoria-pin check
scripts/package-release.sh --version "$version" --output "$S/dist"
```

Unpack the archive for the host and run its `uah --version`. Expect `uah version v$version`.

## 4. Write the notes and refresh the title

Draft the notes and render the title while the release branch settles. Keep the public text in scratch, separate from handoff instructions. Use only changes since the previous tag. Follow the previous release’s sections. Start each bullet with a **bold sentence about what the user sees**. Explain new defaults, name measurement fixtures and end with the **Full Changelog** compare link.

For a minor release, update the version in [title.html](assets/title.html). Check the [model](../internal/app/catalog_defaults.go) and [effort](../internal/app/resolve.go). Render and measure it from the repository root on macOS.

```sh
"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome" --headless=new --disable-gpu \
  --hide-scrollbars --force-device-scale-factor=2 --window-size=1130,961 \
  --default-background-color=00000000 --screenshot="$S/title.png" "file://$PWD/docs/assets/title.html"
sips -g pixelWidth -g pixelHeight "$S/title.png"
```

Check for 2260 × 1922 pixels. Inspect the version, footer and edges before copying the file to `docs/assets/uah.png`.

Follow the [Memoria review loop](documentation/memoria.md#review-loop) until `scripts/memoria-pin check` passes. Commit both title files with the generated `memoria.lock`.

## 5. Publish main, then the tag

Fetch again and verify both local and remote `main` are ancestors of the tested commit. Fast-forward `main` to it and push only `main`. Match the branch **and commit** in `gh run list`. Wait for **CI** and **Memoria documentation** with `gh run watch "$id" --exit-status`. Watch **agentbench tasks** too if its workflow or `tools/agentbench/` changed.

```sh
git tag -a "$tag" -m "uah $tag" main
git push origin "$tag"
gh run list --branch "$tag" --workflow "Release assets"
```

While the tag builds, check both package checkouts and prepare the [package preview](../tools/packagepreview/README.md) with copies of their current recipes. Fill hashes only from verified published archives.

Poll until the tag’s **Release assets** run appears. Watch it to completion, then run `gh release edit "$tag" --notes-file "$notes"`. Verify the notes and the tag’s **Memoria documentation** run.

## 6. Verify packages and report

Follow [Homebrew and AUR](releasing-packages.md#1-get-the-checksums-from-the-release). Verify all four published archives by filename. Audit, upgrade and test Homebrew before pushing the tap. Leave only `PKGBUILD` and `.SRCINFO` staged on `minima` for the owner to sign.

After verifying the published release body, replace incoming links to the temporary release draft with the release URL and delete the draft in the ledger follow-up. Keep the measurements and their reproduction steps. Run Memoria again and leave the published tag in place.

Record the releases in the ledger. Give the owner the tags, commits, release links, workflow IDs and reruns, proxy and checksum results, measurements, package status, signing commands, known gaps and local-only commits.
