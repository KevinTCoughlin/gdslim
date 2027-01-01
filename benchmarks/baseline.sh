#!/usr/bin/env bash
# Exports every fetched benchmark project to Web with the official template
# and prints its size as served: raw, gzip -9 and brotli -q 11, in MB.
# Each project is imported, then must open without errors: that is the check
# that it opens in the current Godot.
#
#   benchmarks/fetch.sh && benchmarks/baseline.sh [DEST]
#
# GODOT names the editor (default: godot); its Web export templates must be
# installed. Needs brotli.
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
dest="$(cd "${1:-$here/../.cache/benchmarks}" && pwd)"
godot="${GODOT:-godot}"
echo "Godot $("$godot" --headless --version | tail -n 1)"

# The spike's stock preset: every resource, official template, no threads.
# A project's include_filter.txt, from its setup script, names other files.
add_web_preset() {
	local presets="$1/export_presets.cfg" index include=""
	if [[ -f "$1/include_filter.txt" ]]; then
		include="$(<"$1/include_filter.txt")"
	fi
	if [[ -f "$presets" ]] && grep -q '^name="Web (stock)"$' "$presets"; then
		return
	fi
	index=$( (grep -c '^\[preset\.[0-9]*\]$' "$presets" 2>/dev/null || true) | head -n 1)
	cat >>"$presets" <<PRESET

[preset.${index:-0}]

name="Web (stock)"
platform="Web"
runnable=false
export_filter="all_resources"
include_filter="$include"
exclude_filter=""
export_path=""

[preset.${index:-0}.options]

custom_template/debug=""
custom_template/release=""
variant/extensions_support=false
variant/thread_support=false
vram_texture_compression/for_desktop=true
vram_texture_compression/for_mobile=false
PRESET
}

mb() { awk -v n="$1" 'BEGIN { printf "%.2f", n / 1e6 }'; }

# Compressed size of a file, kept by content: every stock export ships the
# template's index.wasm unchanged, and brotli -q 11 takes a minute over it.
compressed() {
	local cache
	cache="$dest/sizes/$1-$(shasum -a 256 "$2" | cut -d ' ' -f 1)"
	if [[ ! -s "$cache" ]]; then
		mkdir -p "$dest/sizes"
		case "$1" in
		gzip) gzip -9 -c "$2" | wc -c | tr -d ' ' >"$cache" ;;
		brotli) brotli -q 11 -c "$2" | wc -c | tr -d ' ' >"$cache" ;;
		esac
	fi
	cat "$cache"
}

printf '%-26s %8s %8s %8s\n' project raw gzip brotli
grep -v -e '^#' -e '^[[:space:]]*$' "$here/projects.tsv" | while IFS=$'\t' read -r name _; do
	project="$dest/projects/$name"
	out="$dest/web/$name"
	logs="$dest/logs/$name"
	mkdir -p "$logs"
	# The first import can log errors for files it has yet to generate, such
	# as translations; the project must then open without any.
	"$godot" --headless --path "$project" --import >"$logs/import.log" 2>&1 || true
	"$godot" --headless --path "$project" --import >"$logs/open.log" 2>&1 || true
	# A project can also leave a resource referenced when the editor quits,
	# which is logged as an error at shutdown, not one of opening it.
	if grep -E '^(SCRIPT )?ERROR' "$logs/open.log" |
		grep -vE '^ERROR: [0-9]+ resources still in use at exit' >/dev/null; then
		echo "$name: errors when opened, see $logs/open.log" >&2
		exit 1
	fi
	add_web_preset "$project"
	rm -rf "$out"
	mkdir -p "$out"
	"$godot" --headless --path "$project" --export-release "Web (stock)" "$out/index.html" >"$logs/export.log" 2>&1 || true
	if [[ ! -s "$out/index.wasm" || ! -s "$out/index.pck" ]]; then
		echo "$name: no Web export, see $logs/export.log" >&2
		exit 1
	fi
	raw=0 gz=0 br=0
	for file in "$out"/*; do
		raw=$((raw + $(wc -c <"$file")))
		gz=$((gz + $(compressed gzip "$file")))
		br=$((br + $(compressed brotli "$file")))
	done
	printf '%-26s %8s %8s %8s\n' "$name" "$(mb "$raw")" "$(mb "$gz")" "$(mb "$br")"
done
