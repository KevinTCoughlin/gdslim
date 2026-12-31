#!/usr/bin/env bash
# fetch.sh runs this on its copy of the webrtc project. The demo only prints
# the messages its peers receive, so a screenshot would look the same if none
# arrived. Draw each one on screen instead, sorted, since the peers may
# receive in either order, and without the chat peers' generated node names.
#
#   benchmarks/setup/webrtc.sh PROJECT
set -euo pipefail

# replace FILE OLD NEW: the line must be there, so an upstream change fails.
replace() {
	grep -qF "$2" "$1" || {
		echo "$1: no line with $2" >&2
		exit 1
	}
	local text
	text="$(<"$1")"
	printf '%s\n' "${text//"$2"/"$3"}" >"$1"
}

replace "$1/minimal.gd" 'print("P1 received: ", ' 'Signaling.show_received("P1 received: " + '
replace "$1/minimal.gd" 'print("P2 received: ", ' 'Signaling.show_received("P2 received: " + '
replace "$1/chat.gd" \
	'print(String(get_path()), " received: ", channel.get_packet().get_string_from_utf8())' \
	'Signaling.show_received("chat received: " + channel.get_packet().get_string_from_utf8().get_slice(" /", 0))'
cat >>"$1/Signaling.gd" <<'GD'


var _received: Array[String] = []
var _label: Label


func show_received(line: String) -> void:
	if _label == null:
		_label = Label.new()
		_label.position = Vector2(16, 16)
		add_child(_label)
	_received.push_back(line)
	_received.sort()
	_label.text = "\n".join(_received)
GD
