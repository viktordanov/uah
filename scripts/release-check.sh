#!/usr/bin/env bash
# Fast, local checks before building a release. Only --notes writes to stdout.
set -euo pipefail
export LC_ALL=C GIT_OPTIONAL_LOCKS=0 GIT_NO_LAZY_FETCH=1 GIT_ALLOW_PROTOCOL=
cd "$(dirname "$0")/.."

die() { echo "release-check: $*" >&2; exit 1; }

number='(0|[1-9][0-9]*)'
stable="^v$number[.]$number[.]$number$"
version=${1:-}
tag=v$version
if [[ ! $tag =~ $stable || $# -gt 2 || ( $# -eq 2 && $2 != --notes ) ]]; then
  die "usage: scripts/release-check.sh MAJOR.MINOR.PATCH [--notes]"
fi

head=$(git rev-parse --verify HEAD)
state=$(git status --porcelain --untracked-files=normal --ignore-submodules=none)
[[ -z $state ]] || die "use a clean checkout (git status -sb)"
for ref in refs/heads/main refs/remotes/origin/main; do
  git merge-base --is-ancestor "$ref" "$head" || die "missing $ref or its commits, check the fetched branches"
done
if git show-ref --verify --quiet "refs/tags/$tag"; then
  die "$tag already exists"
fi
previous=$(git for-each-ref --merged="$head" --sort=-v:refname --format='%(refname:strip=2)' 'refs/tags/v*' | grep -E "$stable" | sed -n '1p') ||
  die "no reachable stable release, fetch the tag history"
printf '%s\n' "$previous" "$tag" | sort -VC || die "$tag must follow $previous"

# Parse the module without consulting a parent workspace or downloading anything.
module=$(GOWORK=off GOPROXY=off GOTOOLCHAIN=local GOFLAGS= go mod edit -print)
if grep -Eq '^replace[[:space:]]' <<<"$module"; then
  die "remove replace directives and pin the released modules in go.mod"
fi
if [[ $version == *.0 ]] && ! grep -Fq "($tag)" docs/assets/title.html; then
  die "refresh docs/assets/title.html and the title image for $tag"
fi

# Read the committed draft. Never emit a partial body on a failed check.
draft=docs/ledger/RELEASE-${version%.*}.md
text=$(git cat-file blob "$head:$draft") || die "missing $draft"
marker='<!-- release-notes -->'
notes=$(awk -v marker="$marker" '
  $0 == marker { seen++; next }
  seen && (started || NF) { print; started = 1 }
  END { if (seen != 1) exit 1 }
' <<<"$text") || die "expected one $marker in $draft"
[[ $notes == '## '* ]] || die "start the public notes with a section heading"
range=$previous...$tag
last="**Full Changelog** [$range](https://github.com/viktordanov/uah/compare/$range)"
[[ ${notes##*$'\n'} == "$last" ]] || die "end $draft with $last"

tasks=$(git diff --name-only refs/remotes/origin/main "$head" -- tools/agentbench/ .github/workflows/agentbench.yml)
echo "$range at $head" >&2
echo "Watch CI and Memoria documentation on main." >&2
if [[ -n $tasks ]]; then
  echo "Also watch agentbench tasks." >&2
fi
if [[ ${2:-} == --notes ]]; then
  printf '%s\n' "$notes"
fi
