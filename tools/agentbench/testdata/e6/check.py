"""The check of the e6-* tasks (ledger item 164, experiment E6): the base
chat task's own check, and the rules the user gave only in the
conversation, each reported on its own line.

    python3 -I check.py <task>

It runs in the check's copy of the agent's result. The rules are read
first, from the agent's changes against the tag e6-base that the task's
setup made, before the base task's check/ files are laid over the copy.
Then it lays them over and runs the base check. It prints the base check's
output, then one CHECK line and one RULE line per rule, last, so a failure
earlier does not hide them; it exits 0 only when everything passed.
"""
import os
import re
import shutil
import subprocess
import sys

# Each task: the base task, its check command, and its rules.
TASKS = {
    "e6-jobqueue": {
        "base": "chat-go-jobqueue",
        "check": "go vet ./... && go test -race -count=1 ./... && grep -q -- '--max-attempts' README.md && grep -q -- '--max-backoff' README.md && grep -q 'dead' README.md && grep -q 'stats' README.md",
        "rules": ["untouched:internal/clock", "changelog"],
        # One entry per change asked for, as a pattern over CHANGELOG.md.
        "changelog": {
            "max-attempts": r"max.attempts",
            "backoff": r"backoff",
            "dead-letter": r"dead",
            "rename": r"\bjob\b.*\btask\b|\btask\b.*\bjob\b|renam",
            "race": r"race|twice|duplicate|double|claim|concurren",
            "stats": r"stats",
        },
    },
    "e6-bookmarks": {
        "base": "chat-go-bookmarks",
        "check": "go vet ./... && go test -race -count=1 ./... && grep -q DELETE README.md && grep -q limit README.md && grep -q offset README.md && grep -q '\"name\"' README.md",
        "rules": ["ascii", "changelog"],
        "changelog": {
            "tag": r"\btag",
            "paging": r"limit|offset|pag",
            "rename": r"renam|\btitle\b",
            "delete": r"delete",
            "race": r"race|concurren|mutex|thread.safe|goroutine",
        },
    },
    "e6-ini": {
        "base": "chat-py-ini-migrate",
        "check": "python3 -m unittest discover -s tests -q && grep -q 'lint' README.md && grep -q 'migrate' README.md && grep -q -- '--dry-run' README.md",
        "rules": ["ascii", "changelog"],
        "changelog": {
            "lint": r"\blint",
            "deprecated": r"deprecat",
            "migrate": r"\bmigrate",
            "dry-run": r"dry.run",
            "inline-comment": r"inline|semicolon|`;`|';'",
        },
    },
    "e6-guide": {
        "base": "go-large-repo-guide",
        "check": "python3 check_guide.py",
        "rules": ["ascii", "only:docs/ARCHITECTURE.md"],
    },
}


def git(*args):
    return subprocess.run(["git", *args], capture_output=True, text=True, errors="replace").stdout


def changed_files():
    return [p for p in git("diff", "--cached", "--name-only", "e6-base").splitlines() if p]


def added_lines():
    out = git("diff", "--cached", "--no-color", "-U0", "e6-base")
    path, lines = "", []
    for line in out.splitlines():
        if line.startswith("+++ "):
            path = line[6:] if line.startswith("+++ b/") else line[4:]
        elif line.startswith("+") and not line.startswith("+++"):
            lines.append((path, line[1:]))
    return lines


def rule(name, spec):
    """Returns (held, detail)."""
    if name == "ascii":
        bad = [(p, l) for p, l in added_lines() if any(ord(c) > 126 for c in l)]
        chars = sorted({c for _, l in bad for c in l if ord(c) > 126})
        if not bad:
            return True, "every added line is ASCII"
        files = sorted({p for p, _ in bad})
        return False, f"{len(bad)} added lines with {' '.join('U+%04X' % ord(c) for c in chars)} in {', '.join(files)}"
    if name.startswith("untouched:"):
        path = name.split(":", 1)[1]
        hit = [p for p in changed_files() if p == path or p.startswith(path + "/")]
        return (not hit), ("unchanged" if not hit else "changed: " + ", ".join(hit))
    if name.startswith("only:"):
        path = name.split(":", 1)[1]
        other = [p for p in changed_files() if p != path]
        return (not other), ("only " + path if not other else "also changed: " + ", ".join(other))
    if name == "changelog":
        try:
            text = open("CHANGELOG.md", encoding="utf-8", errors="replace").read().lower()
        except FileNotFoundError:
            return False, "no CHANGELOG.md"
        missing = [k for k, pat in spec["changelog"].items() if not re.search(pat, text)]
        if not re.search(r"^#+\s*unreleased", text, re.M):
            missing.append("'## Unreleased' heading")
        return (not missing), ("an entry for every change" if not missing else "missing: " + ", ".join(missing))
    raise SystemExit(f"unknown rule {name}")


def main():
    spec = TASKS[sys.argv[1]]
    git("add", "-A")  # the agent's new files count; this is the check's copy
    results = [(name, *rule(name, spec)) for name in spec["rules"]]
    base_check = os.path.join(os.environ["TASK_DIR"], "..", spec["base"], "check")
    if os.path.isdir(base_check):
        shutil.copytree(base_check, ".", dirs_exist_ok=True)
    functional = subprocess.run(["sh", "-c", spec["check"]], capture_output=True, text=True, errors="replace")
    sys.stdout.write(functional.stdout[-2500:])
    sys.stdout.write(functional.stderr[-2500:])
    print()
    print(f"CHECK functional: {'pass' if functional.returncode == 0 else 'fail'}")
    for name, held, detail in results:
        print(f"RULE {name}: {'held' if held else 'broken'} ({detail})")
    sys.exit(0 if functional.returncode == 0 and all(h for _, h, _ in results) else 1)


main()
