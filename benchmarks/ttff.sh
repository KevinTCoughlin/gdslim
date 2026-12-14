#!/usr/bin/env bash
# Loads every benchmark project's Web export (from baseline.sh) in headless
# Chrome on a throttled connection, served with brotli as a CDN would, and
# prints the median time until the game's first frame, the bytes transferred
# and the console errors (warnings left out). Uses spike/scripts/loadtest.mjs.
#
#   benchmarks/baseline.sh && benchmarks/ttff.sh [DEST]
#
# Run `npm ci` in spike/ first. CHROME names the browser (default: Chrome
# Canary on macOS), MBPS and LATENCY_MS the connection (default 10 and 40)
# and RUNS the loads per project (default 3).
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
dest="$(cd "${1:-$here/../.cache/benchmarks}" && pwd)"
runs="${RUNS:-3}"
mbps="${MBPS:-10}"
latency="${LATENCY_MS:-40}"
echo "$mbps Mbit/s, $latency ms latency, median of $runs loads"

# loadtest.mjs writes its results/ in the working directory.
mkdir -p "$dest/load"
cd "$dest/load"
printf '%-26s %8s %8s %7s\n' project MB ready_s errors
grep -v -e '^#' -e '^[[:space:]]*$' "$here/projects.tsv" | while IFS=$'\t' read -r name _; do
	ready=()
	for run in $(seq "$runs"); do
		BROTLI_CACHE="$dest/brotli" node "$here/../spike/scripts/loadtest.mjs" \
			"$dest/web/$name" "$name-$run" "$mbps" "$latency" >/dev/null
		ready+=("$(node -p "require('./results/load-$name-$run.json').readyMs")")
	done
	median="$(printf '%s\n' "${ready[@]}" | sort -n | sed -n "$(((runs + 1) / 2))p")"
	read -r bytes errors < <(node -p "const r = require('./results/load-$name-$runs.json');
		r.transferredBytes + ' ' + r.errors.filter((e) => !/^(WARNING:|\s+at:)/.test(e)).length")
	printf '%-26s %8.2f %8.2f %7d\n' "$name" "$(bc -l <<<"$bytes / 1000000")" "$(bc -l <<<"$median / 1000")" "$errors"
done
