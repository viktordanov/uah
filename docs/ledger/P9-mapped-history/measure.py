"""Run the P9 comparison from a disposable export or measure an existing fixture."""
import json
import os
import pathlib
import statistics
import subprocess
import sys
import tempfile

BASE = "1eafec5ec559120f715052573ea12bb20c3eae14"
HERE = pathlib.Path(__file__).resolve().parent
MODES = ("stock", "small", "borrow1m", "slice", "mmap")
SAMPLES = 9


def measure(root, setup):
    env = dict(PATH=os.environ["PATH"], HOME=str(root / "home"), GOMAXPROCS="2",
               UAH_HOME=str(root / "home/.uah"), CODEX_HOME=str(root / "home/.codex"),
               SHELL="/bin/sh", TMPDIR=str(root))

    def run(*args):
        return json.loads(subprocess.check_output([root / "p9", root, *args], env=env, cwd=root))

    if setup:
        (root / "home").mkdir()
        print(run("fixture"))
    print(run("stock", "build"))
    paths = list((root / "fixture/home/.uah/runs").glob("*/events.jsonl"))
    print("event files", len(paths), "bytes", sum(p.stat().st_size for p in paths))
    metrics = ["ms", "alloc", "mallocs", "heap", "maxrss", "minor", "major"]
    print("span mode", *metrics)
    for span, modes in [("first", MODES), ("full", MODES), ("seek", ("pread", "mapped"))]:
        by_mode = {mode: [] for mode in modes}
        hashes = set()
        for i in range(SAMPLES):
            j = i % len(modes)
            for mode in modes[j:] + modes[:j]:
                result = run(mode, span)
                hashes.add(result["checksum"])
                by_mode[mode].append(result)
        if len(hashes) != 1:
            raise RuntimeError(f"Different content in {span}: {hashes}")
        for mode, samples in by_mode.items():
            print(span, mode, *(statistics.median(s[k] for s in samples) for k in metrics))


def build(root):
    source = root / "src"
    source.mkdir()
    with (root / "base.tar").open("wb") as f:
        subprocess.run(["git", "archive", BASE], cwd=HERE, stdout=f, check=True)
    subprocess.run(["tar", "-xf", root / "base.tar"], cwd=source, check=True)
    subprocess.run(["git", "apply", "--unidiff-zero", HERE / "probe.patch"], cwd=source, check=True)
    subprocess.run(["go", "build", "-p", "2", "-o", root / "p9", "./cmd/p9"],
                   cwd=source, env=dict(os.environ, GOMAXPROCS="2"), check=True)


if __name__ == "__main__":
    if len(sys.argv) == 2:
        measure(pathlib.Path(sys.argv[1]).resolve(), False)
    else:
        with tempfile.TemporaryDirectory(prefix="uah-p9-") as work:
            scratch = pathlib.Path(work).resolve()
            build(scratch)
            measure(scratch, True)
