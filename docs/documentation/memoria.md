# Maintain the documentation with Memoria

[Memoria](https://github.com/viktordanov/rs-memoria) connects each README to the files it covers and reports when a README needs review.
Use the same Memoria executable version as CI (currently 0.9.2, configuration `version = 3`). From the repository root, run `scripts/memoria-pin check` to check the installed version and the documentation. The wrapper needs Python 3 and reads the [managed workflow record](../../.github/memoria-workflows/memoria.yml.json). It stops before running a command with the wrong version. Use `scripts/memoria-pin` in place of `memoria` throughout the review loop.

To change the pin, use the new binary to run `memoria integrations github upgrade --apply`, then check the workflow and its record together. The review packet specifies exactly what to read.

## Which README covers a file

A README covers selected files in its own folder and below it. It stops covering a subfolder only when it links to or imports a README in that subfolder: a handoff.
The root README hands off to the package READMEs and [docs index](../README.md). The index covers the ledger, local rules, design records and release history. It hands off the [architecture](../architecture/README.md) and study folders to their linked READMEs. [Make and verify a change](../agents/changes.md) opts in separately with markers.

The [docs selection rules](../README.memoria.toml) skip temporary `docs/ledger/RELEASE-X.Y.md` drafts. Keep the draft in Git. [Release preflight](../../scripts/release-check.sh) reads it from the candidate commit. The ledger, release guide and [release evidence](../releases.md) stay in scope.

A ledger change can make the docs index pending even when its description is still accurate. Review that file against the change. A new evidence folder with a README needs a link in its parent index. Keep `files=` paths current when material moves. A current lock establishes review of these inputs. It cannot certify that a design shipped or that a ledger condition passed.

A section's `files=` must name files that its README covers, never another README or a file in a handed-off folder.
Map each covered file to the section that describes it. A change to an unmapped file needs a full review of every source. If no section describes a file, leave it unmapped.
An entry is a path, a pattern such as `internal/images/**` or `cmd/uah/sessions*.go`, or an exclusion such as `!.github/workflows/memoria.yml`. A focused review reads every literal path of a suggested section, but only the changed matches of a pattern. After a file is added, removed or renamed, the next review is still a full one.

The [section guide](sections.md) still says not to use globs, which was true before Memoria 0.9. Correct it with the next change to the guidance. Any edit to that guide or to the [writing rules](writing.md) makes the next review of every README a full one, so collect such edits.

The root [configuration](../../memoria.toml) normally excludes Go tests and fixtures. It includes the agent benchmark’s task definitions, setup scripts, generators, services and MCP server. The [performance guide’s local configuration](../../tools/perf/README.memoria.toml) includes the drivers for concurrent processes and runtime benchmarks. These files implement documented commands. Changes to them trigger a review of the owning guide.

## When CI fails

The [Memoria workflow](../../.github/workflows/memoria.yml) runs `memoria check` on every push and pull request.
CI never reviews or acknowledges. When it fails, review the pending READMEs locally and commit the updated `memoria.lock`.

## Review loop

Run every command from the repository root. Keep review artifacts outside the repository: `--save` refuses a folder inside it.

```sh
mkdir -p /tmp/uah-memoria
memoria review
```

1. If the plan says to render, run `memoria render <README>` and read the plan again.
2. Save the artifact of the next README: `memoria review <README> --save /tmp/uah-memoria`. It prints the saved path and the `ack` command.
3. Read `memoria review <README>`: the Git hunk under each changed input, the review mode, and `memoria guidance <README>`. Add `--details` when a hunk is cut.
4. Read the sources the mode requires, then the whole README. `full_baseline` means every covered source.
5. Edit the prose if it no longer matches the code. After any edit, save a fresh artifact.
6. Acknowledge the saved artifact. The token comes from the artifact:

```sh
memoria ack <README> \
  --packet /tmp/uah-memoria/<artifact>.json \
  --reviewer <your-label> \
  --result updated \
  --note "<what you verified against this revision>"
```

Use `--result no-update` when the prose was already correct. Repeat until the plan is empty, then run `memoria check`. Review providers before consumers: the root README imports the docs summary, so it comes last.
Never edit an import body by hand, never edit `memoria.lock`, and never acknowledge when the plan is empty.

Routine commands print results, warnings, and errors only. Add `--verbose` or run `memoria lint` to see advisory hints.
A write command waits up to 10 seconds for another writer's lock. If it then reports `state_busy`, run the same command again.

## When the documentation rules change

A change to `docs/documentation/writing.md`, `docs/documentation/sections.md`, or the guidance in `memoria.toml` does not make a README pending, and `memoria check` still passes.
Run `memoria guidance --changed` to list the READMEs reviewed under older guidance. For each README that the change affects, run `memoria invalidate doc:<README> --reason "<what changed>"`, then follow the review loop. Never acknowledge a README only to clear this list.

## Adding a README

Add a README only for a reader who needs a contract of its own. Give it a `summary` export, link it from the README responsible for that directory (the handoff), and render affected imports. For study folders, link from `docs/README.md`.
Then follow the review loop.
