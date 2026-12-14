#!/usr/bin/env bash
# Build a Godot web export template (release, no threads) from godot-src.
# usage: build_template.sh <name> [extra scons args...]
set -euo pipefail
here="$(cd "$(dirname "$0")/.." && pwd)"
name="$1"; shift
source "$here/emsdk/emsdk_env.sh" >/dev/null 2>&1
cd "$here/godot-src"
start=$(date +%s)
scons platform=web target=template_release threads=no production=yes -j"$(sysctl -n hw.ncpu)" "$@"
mkdir -p "$here/templates/$name"
cp bin/godot.web.template_release.wasm32.nothreads.zip "$here/templates/$name/web_nothreads_release.zip"
echo "built $name in $(( $(date +%s) - start ))s: $*" | tee -a "$here/results/builds.log"
