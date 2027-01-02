#!/usr/bin/env bash
# fetch.sh runs this on its copy of the Pong project. The ball's direction
# and the power-ups are random and seeded anew at every start, so no two
# runs would draw the same game. Seed them when the game scene is ready.
#
#   benchmarks/setup/pong-enet.sh PROJECT
set -euo pipefail

script="$1/Main/jogo.gd"
# The project's scripts have CRLF or LF line endings; the line keeps its own.
[[ "$(grep -c '^func _ready():' "$script")" == 1 ]] || {
	# An upstream change that drops what this fixes fails here.
	echo "$script: not one _ready to seed" >&2
	exit 1
}
awk '
	{ print }
	/^func _ready\(\):/ { eol = sub(/\r$/, "") ? "\r" : ""; print "\tseed(42)" eol }
' "$script" >"$script.new"
mv "$script.new" "$script"
