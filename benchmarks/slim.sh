#!/usr/bin/env bash
# Runs gdslim on every fetched benchmark project: analyze, then build and
# verify each preset, playing benchmarks/scenarios/<name>.txt (or verify's
# default of one screenshot). Prints one row per project and preset, tab-
# separated, as in results.tsv: the official, baseline and slim exports'
# sizes in MB, verify's verdict against the baseline build (its default),
# the most pixels any screenshot has differing, and the throttled first-
# frame medians in seconds of the three builds (verify's defaults: 10
# Mbit/s, 40 ms, brotli, median of 3).
#
#   benchmarks/fetch.sh && benchmarks/slim.sh [DEST] > benchmarks/results.tsv
#
# GDSLIM names gdslim (default: gdslim on PATH), GODOT the editor, and
# PRESETS the presets (default: safe smallest). gdslim build's own variables
# (GODOT_SRC, EMSDK, SCONS, GDSLIM_CACHE) and flags in BUILD_FLAGS, such as
# -official-template, go to every build. Each build and verify writes into
# DEST/slim/<name>-<preset>/. Needs jq and brotli.
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
dest="$(cd "${1:-$here/../.cache/benchmarks}" && pwd)"
gdslim="${GDSLIM:-gdslim}"
godot="${GODOT:-godot}"
presets="${PRESETS:-safe smallest}"
# The project's Godot version, not the editor's: projects.tsv's pinned
# commits declare 4.6 or 4.7 and open in 4.8.
version="$("$godot" --headless --version | tail -n 1 | cut -d . -f 1,2)"
mkdir -p "$dest/slim"

mb() { awk -v n="$1" 'BEGIN { printf "%.2f", n / 1e6 }'; }
# Seconds from milliseconds; "-" for a build that had no first frame.
s() { if [[ "$1" =~ ^[0-9]+$ ]]; then awk -v n="$1" 'BEGIN { printf "%.2f", n / 1000 }'; else echo -; fi; }

printf 'project\tpreset\tofficial_raw\tofficial_brotli\tbaseline_raw\tbaseline_brotli\tslim_raw\tslim_brotli\tverdict\tmax_differing\tfirst_frame_official\tfirst_frame_baseline\tfirst_frame_slim\n'
grep -v -e '^#' -e '^[[:space:]]*$' "$here/projects.tsv" | while IFS=$'\t' read -r name _; do
	project="$dest/projects/$name"
	# Test code the game never loads stays out of the slim export, as the
	# project's own Web preset leaves it out.
	exclude=()
	if [[ "$name" == magic-square ]]; then
		exclude=(-exclude 'tests/*, addons/gut/*')
	fi
	scenario=()
	if [[ -f "$here/scenarios/$name.txt" ]]; then
		scenario=(-scenario "$here/scenarios/$name.txt")
	fi
	profile="$dest/slim/$name.gdbuild"
	"$gdslim" analyze -godot "$version" -editor "$godot" "${exclude[@]}" -o "$profile" "$project" >"$dest/slim/$name.analyze.json"
	for preset in $presets; do
		out="$dest/slim/$name-$preset"
		# shellcheck disable=SC2086 # BUILD_FLAGS is a list of flags
		"$gdslim" build -editor "$godot" -preset "$preset" -profile "$profile" "${exclude[@]}" \
			${BUILD_FLAGS:-} -o "$out" "$project" >/dev/null 2>"$out.build.log" || {
			echo "$name $preset: build failed, see $out.build.log" >&2
			continue
		}
		status=0
		"$gdslim" verify "${scenario[@]}" "$out" >/dev/null 2>"$out/verify.log" || status=$?
		if ((status != 0 && status != 3)); then
			echo "$name $preset: verify failed, see $out/verify.log" >&2
			continue
		fi
		row=("$name" "$preset")
		for e in official baseline slim; do
			row+=("$(mb "$(jq ".$e.sizes.total.raw" "$out/build.json")")" "$(mb "$(jq ".$e.sizes.total.brotli" "$out/build.json")")")
		done
		row+=("$(jq -r 'if .verdict.accepted then "accepted" else "refused" end' "$out/verify.json")"
			"$(jq '[.screenshots[].differing] | max // 0' "$out/verify.json")")
		for e in official baseline slim; do
			row+=("$(s "$(jq --arg e "$e" '.first_frame.builds[] | select(.name == $e) | if .failure then "-" else .ready_ms end' "$out/verify.json")")")
		done
		(
			IFS=$'\t'
			echo "${row[*]}"
		)
	done
done
