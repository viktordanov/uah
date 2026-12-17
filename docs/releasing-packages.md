# Release uah on Homebrew and AUR

Start with the [release checklist](releasing.md#release-checklist). Use Bash, the selected `version` without `v` and the same absolute scratch path `S` as the [release guide](releasing.md). The package pages link to the release. Verify the [published changelog](releasing.md#5-publish-main-then-the-tag) before updating either package.

## While the archives build

Check the [tap](#2-update-and-publish-the-homebrew-formula) and [Arch checkout](#3-build-on-arch-and-hand-off-the-signed-aur-push). Copy the current `Formula/uah.rb` and `PKGBUILD` to `$S/uah.rb` and `$S/PKGBUILD`. Preserve staged work on `minima`. Use the clean upstream recipe if the previous update still awaits signing.

## 1. Get the checksums from the release

Download the four published archives and their four sidecars to a new directory. Keep local rehearsal builds separate.

```bash
assets=$(mktemp -d "$S/assets.XXXXXX")
gh release download "v$version" --repo viktordanov/uah --dir "$assets" \
  --pattern '*.tar.gz' --pattern '*.sha256'
(cd "$assets" && shasum -a 256 -c *.sha256)
```

Expect four successful checks for `aarch64-apple-darwin`, `x86_64-apple-darwin`, `aarch64-unknown-linux-gnu` and `x86_64-unknown-linux-gnu`. Match hashes to filenames.

From the uah checkout with the tag and cached Go dependencies, [preview both recipes](../tools/packagepreview/README.md) together. The output directory must be new.

```bash
GOWORK=off GOPROXY=off go run -mod=readonly ./tools/packagepreview \
  -version "$version" -assets "$assets" -formula "$S/uah.rb" \
  -pkgbuild "$S/PKGBUILD" -out "$S/preview"
```

This checks the archives and fills all six hashes. Compare the output with the original recipes and confirm the originals still match their checkouts. Keep the approved changelog. The generated `preview/notes.md` is only a comparison aid. Now the two package checks can run in parallel.

## 2. Update and publish the Homebrew formula

1. Open the maintainer’s tap with `cd "$(brew --repository viktordanov/tap)"`. If it is missing, run `brew tap viktordanov/tap`. Check `git status --short --branch` and run `git pull --ff-only` from a clean `main`.
2. Apply the reviewed patch with `git apply "$S/preview/uah.rb.diff"` from the tap root. Check `git diff -- Formula/uah.rb` for exactly four URL and checksum pairs. The tag and archive name must both contain the new version.
3. Run `brew audit --strict viktordanov/tap/uah`. If Homebrew requires explicit trust, use `brew trust --formula viktordanov/tap/uah` for this formula alone. To keep that trust temporary, set `export XDG_CONFIG_HOME="$(mktemp -d)"` in a subshell for the trust, audit, install and test commands.
4. Run `HOMEBREW_NO_AUTO_UPDATE=1 brew install viktordanov/tap/uah`, or use `brew upgrade` with the same flag and formula if it was already installed. Run `brew test viktordanov/tap/uah` and `"$(brew --prefix uah)/bin/uah" --version`. If you installed uah **only for this test**, remove the test copy with `HOMEBREW_NO_AUTOREMOVE=1 brew uninstall uah`. Keep any pre-existing installation.
5. Publish from the tap checkout after the audit and test pass.

   ```bash
   git add Formula/uah.rb
   git commit -m "uah $version"
   git push origin main
   ```

## 3. Build on Arch and hand off the signed AUR push

Connect to the maintainer host and inspect the existing AUR checkout before pulling.

```sh
ssh minima
cd ~/Projects/Collaborative/AUR/aur-uah-bin
git status --short --branch --untracked-files=all
git diff --cached
git ls-remote origin refs/heads/master
```

On a clean `master` with no unpublished commits, run `git pull --ff-only`. Stop if the pull fails.

An earlier release may still be staged for signing. Compare `git rev-parse HEAD` with the remote SHA and check the entire diff. If the two commits match and the only changes are the previous release’s version and checksums in `PKGBUILD` and the corresponding `.SRCINFO`, save the staged patch outside the checkout. Run `git pull --ff-only` and build the new version in a clean temporary clone. After the build passes, verify the original checkout and index are unchanged, then copy back and stage just the two tested files. One signed push covers the update. Stop for any other local changes.

Transfer the reviewed `$S/preview/PKGBUILD` to the clean build checkout on `minima`. Verify `pkgver` without `v`, `pkgrel=1` for a new upstream version, and the two **Linux** hashes against their filenames. The source URLs already interpolate `pkgver`.

```sh
makepkg --printsrcinfo > .SRCINFO
makepkg --cleanbuild --clean
git add PKGBUILD .SRCINFO
git diff --cached --check
git diff --cached
```

`makepkg` verifies the host architecture's archive, runs the version and shell-completion checks, and builds `uah-bin`. The established handoff is to leave **only `PKGBUILD` and `.SRCINFO` staged** on `minima`. Report the package as *staged*, not published.

The maintainer sets `version` in a shell with the signing key available and finishes the push.

```sh
cd ~/Projects/Collaborative/AUR/aur-uah-bin
git commit -m "uah ${version:?set the release version}" && git push origin master
```

Confirm the public [AUR package](https://aur.archlinux.org/packages/uah-bin) shows the expected version and package revision. If signing is unavailable, leave the changes staged for the maintainer and keep signing enabled.
