#!/bin/bash
# Performance baseline for uah (ledger P20). Measures one or more revisions,
# interleaved, and writes results.csv and summary.md to an output folder.
#
#   docs/design/P20-baseline/baseline.sh [-r ROUNDS] [-o OUT] [-q] REV [REV...]
#
# Each round runs every revision once; odd rounds go in the given order,
# even rounds in reverse (A B, B A, ...), so drift in machine load falls on
# both sides. Each revision gets a detached worktree under OUT, with the
# probes in probes/ copied in as Go files; the worktrees are removed at the
# end. Every row records the 1-minute load average when it was measured.
# -q runs a quick subset (no fish end-to-end, no large fixtures).
#
# Needs: go, git, python3, hyperfine, macOS (sandbox-exec). Runs uah only
# with scratch homes (UAH_HOME and CODEX_HOME under OUT). Shell launches and
# the fish end-to-end benchmark use the real HOME, so each shell reads the
# owner's startup files as a session's commands do; nothing else reads it.
set -euo pipefail

here=$(cd "$(dirname "$0")" && pwd)
repo=$(git -C "$here" rev-parse --show-toplevel)
rounds=3
out=""
quick=0
while getopts "r:o:q" opt; do
	case $opt in
	r) rounds=$OPTARG ;;
	o) out=$OPTARG ;;
	q) quick=1 ;;
	*) exit 2 ;;
	esac
done
shift $((OPTIND - 1))
[ $# -ge 1 ] || { echo "usage: $0 [-r ROUNDS] [-o OUT] [-q] REV [REV...]" >&2; exit 2; }
[ -n "$out" ] || out=$(mktemp -d "${TMPDIR:-/tmp}/uah-baseline-XXXXXX") # each run its own
mkdir -p "$out"
out=$(cd "$out" && pwd)
csv="$out/results.csv"
echo "rev,round,group,metric,value,unit,load1" >"$csv"
unset GOCACHE GOWORK
export GOWORK=off
server=""

cleanup() {
	[ -n "$server" ] && kill "$server" 2>/dev/null || true
	for t in "$out"/tree-*; do [ -d "$t" ] && git -C "$repo" worktree remove --force "$t" 2>/dev/null; done
	git -C "$repo" worktree prune
}
trap cleanup EXIT

load1() { sysctl -n vm.loadavg | awk '{print $2}'; }
parse() { python3 -I "$here/parse.py" "$@" >>"$csv"; }

# A model endpoint that records nothing and answers every request with 400,
# so `uah exec` stops right after its first request. It binds a port the
# system picks and reports it in a file, so concurrent runs never share one.
cat >"$out/refuse.py" <<'PY'
import http.server, os, sys
class H(http.server.BaseHTTPRequestHandler):
    def do_POST(self):
        self.rfile.read(int(self.headers.get("Content-Length") or 0))
        self.send_response(400); self.send_header("Content-Type", "application/json"); self.end_headers()
        self.wfile.write(b'{"error":{"message":"baseline","type":"invalid_request_error"}}')
    def log_message(self, *a): pass
srv = http.server.HTTPServer(("127.0.0.1", 0), H)
with open(sys.argv[1] + ".tmp", "w") as f:
    f.write(str(srv.server_address[1]))
os.replace(sys.argv[1] + ".tmp", sys.argv[1])
srv.serve_forever()
PY
portfile="$out/refuse.port.$$"
rm -f "$portfile"
python3 -I "$out/refuse.py" "$portfile" &
server=$!
disown "$server" # cleanup stops it; no job notice
for _ in $(seq 50); do [ -s "$portfile" ] && break; sleep 0.1; done
port=$(cat "$portfile" 2>/dev/null) || { echo "the stub endpoint did not start" >&2; exit 1; }

prepare() { # rev -> worktree path
	local rev=$1 sha dir
	sha=$(git -C "$repo" rev-parse --short "$rev")
	dir="$out/tree-$sha"
	if [ ! -d "$dir" ]; then
		git -C "$repo" worktree add -q --detach "$dir" "$sha"
		cp "$here/probes/perf_scenarios.go.txt" "$dir/tools/perf/perf/zz_baseline_scenarios.go"
		cp "$here/probes/perf_internal_test.go.txt" "$dir/tools/perf/perf/zz_baseline_internal_test.go"
		cp "$here/probes/embedded_internal_test.go.txt" "$dir/internal/engine/embedded/zz_baseline_internal_test.go"
		cp "$here/probes/render_test.go.txt" "$dir/internal/tui/render/zz_baseline_test.go"
		cp "$here/probes/heap.go.txt" "$dir/cmd/uah/zz_baseline_heap.go"
		(cd "$dir" && go build -o "$out/uah-$sha" ./cmd/uah)
	fi
	echo "$dir"
}

uah_env() { # runs uah with a scratch home
	local h="$out/home"
	mkdir -p "$h/.uah" "$h/.codex" "$h/ws"
	env -i PATH=/usr/bin:/bin:/usr/sbin:/sbin HOME="$h" UAH_HOME="$h/.uah" CODEX_HOME="$h/.codex" \
		XDG_CONFIG_HOME="$h/xdg" XDG_STATE_HOME="$h/xdg" XDG_CACHE_HOME="$h/xdg" OPENAI_API_KEY=baseline \
		SHELL=/bin/sh TMPDIR="${TMPDIR:-/tmp}" "$@"
}

measure() { # rev round
	local rev=$1 rnd=$2 dir sha bin l
	dir=$(prepare "$rev")
	sha=$(basename "$dir" | sed 's/^tree-//')
	bin="$out/uah-$sha"
	echo "== $sha round $rnd" >&2
	(
		cd "$dir"
		# 1. Shell launches: uah's wrapped launch and a plain one.
		l=$(load1)
		BASELINE_REAL_HOME="$HOME" go test -run '^$' -bench '^BenchmarkBaselineLaunch$' -benchtime 20x ./tools/perf/perf/ 2>&1 |
			parse bench "$sha" "$rnd" launch "$l"
		# 2. Commands per turn, /bin/sh, scratch HOME.
		l=$(load1)
		BASELINE_SHELL=/bin/sh go test -run '^$' -bench '^BenchmarkBaselineCommands$' -benchtime 10x ./tools/perf/perf/ 2>&1 |
			parse bench "$sha" "$rnd" commands "$l"
		# 3. The same with fish and the real HOME, after the session's fish
		#    snapshot is ready (BASELINE_SETTLE, default 5s; 0 measures the
		#    first commands of a session instead).
		if [ "$quick" = 0 ] && [ -x /opt/homebrew/bin/fish ]; then
			l=$(load1)
			BASELINE_SETTLE="${BASELINE_SETTLE:-5s}" BASELINE_SHELL=/opt/homebrew/bin/fish BASELINE_REAL_HOME="$HOME" go test -run '^$' -bench '^BenchmarkBaselineCommands$' -benchtime 5x ./tools/perf/perf/ 2>&1 |
				parse bench "$sha" "$rnd" commands "$l"
		fi
		# 4. Resume (plain and after a rewind) and /status cache accounting.
		local sizes=medium,large
		[ "$quick" = 1 ] && sizes=medium
		l=$(load1)
		go run ./tools/perf -sizes "$sizes" -run '^(tui|tui-rewound|status)/(medium|large)$' -count 3 -out "$out/perf-$sha-$rnd.json" >/dev/null 2>&1
		parse perf "$sha" "$rnd" "$l" "$out/perf-$sha-$rnd.json"
		# 5. TUI frames: streaming and subagents.
		l=$(load1)
		go test -run '^$' -bench '^BenchmarkBaselineFrame$' -benchtime 500x -benchmem ./internal/tui/render/ 2>&1 |
			parse bench "$sha" "$rnd" frame "$l"
		# 6. Reviewer view per request.
		l=$(load1)
		go test -run '^$' -bench '^BenchmarkBaselineReviewView$' -benchtime 50x ./internal/engine/embedded/ 2>&1 |
			parse bench "$sha" "$rnd" review "$l"
		# 7. A fresh subagent's first request against its parent's.
		l=$(load1)
		BASELINE_OUT="$out/subagent-$sha-$rnd.json" go test -count=1 -run '^TestBaselineSubagentPrefix$' ./tools/perf/perf/ >/dev/null 2>&1
		parse json "$sha" "$rnd" subagent "$l" "$out/subagent-$sha-$rnd.json"
	)
	# 8. Idle heap and RSS of `uah exec --stdin` after its first request.
	l=$(load1)
	rm -f "$out/heap-$sha-$rnd"
	(sleep 8) | uah_env UAH_BASELINE_HEAP="$out/heap-$sha-$rnd" GODEBUG=memprofilerate=1 "$bin" exec -C "$out/home/ws" \
		--provider openai -m gpt-6.3-astra --base-url "http://127.0.0.1:$port/v1" --max-attempts 1 -q --ephemeral --stdin "hi" >/dev/null 2>&1 &
	local pid=$! uah rss
	sleep 5
	uah=$(pgrep -f "^$bin exec" | head -1 || true)
	rss=$( [ -n "$uah" ] && ps -o rss= -p "$uah" | tr -d ' ' || true)
	[ -n "$uah" ] && kill "$uah" 2>/dev/null || true
	wait "$pid" 2>/dev/null || true
	[ -n "$rss" ] && echo "rss_mib $(echo "scale=2; $rss/1024" | bc)" >>"$out/heap-$sha-$rnd"
	[ -f "$out/heap-$sha-$rnd" ] && parse kv "$sha" "$rnd" idle "$l" "$out/heap-$sha-$rnd"
	# 9. Startup: --version, and exec to its first request (and exit).
	l=$(load1)
	hyperfine -N --warmup 3 --runs 30 --export-json "$out/hf-$sha.json" "$bin --version" >/dev/null 2>&1
	parse hyper "$sha" "$rnd" startup "$l" version "$out/hf-$sha.json"
	l=$(load1)
	(cd "$out/home/ws" && hyperfine -N --warmup 2 --runs 15 -i --export-json "$out/hf-$sha.json" \
		"$out/run-exec.sh $bin" >/dev/null 2>&1) || true
	parse hyper "$sha" "$rnd" startup "$l" exec_first_request "$out/hf-$sha.json"
	l=$(load1)
	uah_env GODEBUG=inittrace=1 "$bin" --version 2>&1 >/dev/null |
		awk '/^init/{t+=$5} END{print "init_ms", t}' >"$out/init-$sha"
	parse kv "$sha" "$rnd" startup "$l" "$out/init-$sha"
}

cat >"$out/run-exec.sh" <<SH
#!/bin/sh
h="$out/home"
exec env -i PATH=/usr/bin:/bin:/usr/sbin:/sbin HOME="\$h" UAH_HOME="\$h/.uah" CODEX_HOME="\$h/.codex" \
	XDG_CONFIG_HOME="\$h/xdg" XDG_STATE_HOME="\$h/xdg" XDG_CACHE_HOME="\$h/xdg" OPENAI_API_KEY=baseline SHELL=/bin/sh \
	TMPDIR="${TMPDIR:-/tmp}" "\$1" exec -C "\$h/ws" --provider openai -m gpt-6.3-astra \
	--base-url "http://127.0.0.1:$port/v1" --max-attempts 1 -q --ephemeral "hi"
SH
chmod +x "$out/run-exec.sh"
mkdir -p "$out/home/ws"

for ((r = 1; r <= rounds; r++)); do
	if ((r % 2)); then order=("$@"); else order=(); for ((i = $#; i >= 1; i--)); do order+=("${!i}"); done; fi
	for rev in "${order[@]}"; do measure "$rev" "$r"; done
done
python3 -I "$here/parse.py" summary "$csv" >"$out/summary.md"
echo "results: $csv"
echo "summary: $out/summary.md"
