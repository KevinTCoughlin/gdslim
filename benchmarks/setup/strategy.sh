#!/usr/bin/env bash
# fetch.sh runs this on its copy of the strategy project. It sets a game up
# and plays each AI's turn on a thread, and a Web export without thread
# support (the default) starts none: Start Game shows "Loading..." for ever.
# Do both on the main thread instead. The main menu's background game is on a
# thread too and stays off: it is decoration, seeded at random.
#
#   benchmarks/setup/strategy.sh PROJECT
set -euo pipefail

# Replaces the one line of a script that holds $2, whole, by $3.
replace() {
	[[ "$(grep -cF -- "$2" "$1")" == 1 ]] || {
		# An upstream change that drops what this fixes fails here.
		echo "$1: not one line holds: $2" >&2
		exit 1
	}
	FROM="$2" TO="$3" awk '
		index($0, ENVIRON["FROM"]) {
			match($0, /^\t*/)
			$0 = substr($0, 1, RLENGTH) ENVIRON["TO"]
		}
		{ print }
	' "$1" >"$1.new"
	mv "$1.new" "$1"
}

menu="$1/source/main_menu/play_menu/play_menu.gd"
# The call's arguments stay on the next lines, and one of its two closing
# brackets goes with bind.
replace "$menu" '_load_thread.start(_setup_game.bind(' '_setup_game.call_deferred('
awk '
	/_setup_game\.call_deferred\($/ { inside = 1 }
	inside && /^\t\)\)$/ { $0 = "\t)"; inside = 0; closed = 1 }
	{ print }
	END { exit !closed }
' "$menu" >"$menu.new" || {
	echo "$menu: the call does not close as it did" >&2
	exit 1
}
mv "$menu.new" "$menu"

replace "$1/source/players/ai/ai_thread.gd" \
	'_thread.start(_thread_function.bind(ai, game, player))' \
	'_thread_function.call_deferred(ai, game, player)'
