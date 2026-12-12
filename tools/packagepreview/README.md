<!-- memoria:section id="overview" files="main.go release.go" -->
# Preview release packages

<!-- memoria:export id="summary" -->
`tools/packagepreview` reads an existing local tag, its four release archives and two package templates. It drafts release notes, a Homebrew formula and patch, and an AUR `PKGBUILD` in a new scratch directory. The tool works offline and never builds, installs or publishes a package.
<!-- /memoria:export -->

## Prepare a draft

Start at the root of a uah checkout with Git, cached Go dependencies and the local release history. Supply `-repo DIR` to read a different checkout. The version must be a stable `MAJOR.MINOR.PATCH` with a corresponding `v` tag. The compare link starts at the greatest earlier stable version reachable from that tag.

Set `scratch` to an existing scratch directory containing the inputs below. Run twice with fresh destinations to check reproducibility. The tool refuses an existing output path, so rerunning it leaves human edits intact.

```sh
GOPROXY=off go build -mod=readonly -o "$scratch/packagepreview" ./tools/packagepreview
for run in a b
do
  "$scratch/packagepreview" -version 1.21.0 \
    -assets "$scratch/assets" \
    -formula "$scratch/tap/Formula/uah.rb" \
    -pkgbuild "$scratch/aur/PKGBUILD" \
    -out "$scratch/preview-$run"
done
diff -ru "$scratch/preview-a" "$scratch/preview-b"
```

Review all four output files before using the [release runbook](../../docs/releasing-packages.md).

- `notes.md` groups commit subjects and omits internal chores, tests and documentation, including changes scoped to `test` or `tests`. The draft selects commits that touch `cmd/`, `internal/`, `go.mod` or `go.sum`, excluding test files and fixtures, READMEs, attribution files, the prompt comparison patch and the model catalog’s source record, test helper and maintenance commands. A change to an embedded Markdown prompt still qualifies, even when the commit also changes maintenance tools. Edit the bullets to explain what changed for users. Keep the final compare link.
- `Formula/uah.rb` and `uah.rb.diff` show the same update. The patch is relative to the tap root. Git settings in a checkout enclosing the scratch directory cannot change the patch. An already current formula produces an empty patch.
- `PKGBUILD` uses the two Linux hashes. A new upstream version resets `pkgrel` to `1`. For an existing version the release number stays unchanged.

<!-- /memoria:section -->

<!-- memoria:section id="checks" files="archive.go formula.go arch.go" -->
## Check the inputs

The assets directory must contain exactly four `uah-VERSION-TARGET.tar.gz` archives and four corresponding `.tar.gz.sha256` files. Each checksum line contains a lowercase SHA-256 digest, two spaces, the exact archive basename and a newline. Supply ordinary files from a trusted source. A matching checksum detects corruption but cannot authenticate the publisher.

| Target | Homebrew branch | Arch field |
| --- | --- | --- |
| `aarch64-apple-darwin` | macOS ARM | — |
| `x86_64-apple-darwin` | macOS Intel | — |
| `aarch64-unknown-linux-gnu` | Linux ARM | `sha256sums_aarch64` |
| `x86_64-unknown-linux-gnu` | Linux Intel | `sha256sums_x86_64` |

The tool reads each archive in memory with limits of 64 MiB compressed and 128 MiB expanded. It checks the versioned directory, file names and modes, the ELF or Mach-O target, Go build metadata and a linked version string. `LICENSE`, `NOTICE` and `THIRD_PARTY_NOTICES.md` must match the tagged files byte for byte.

Use the maintained tap and AUR templates for the target version or an earlier one. The tool refuses changes to the expected download paths, platform branches or installation checks. If the templates change, review those checks before updating the tool.

Shell completions are generated at package time. The preview checks the recipe text for completion generation, version checks and the Arch installation paths. The Arch template must keep `options=('!strip' '!debug')` so it cannot silently disable `check()`. The command resolves the output parent before interpreting `..` across a symlink. It never runs a downloaded binary or evaluates either template. Runtime version, audit, completion and installation checks remain with the maintainer.
<!-- /memoria:section -->
