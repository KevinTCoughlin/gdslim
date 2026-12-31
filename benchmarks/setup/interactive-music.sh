#!/usr/bin/env bash
# fetch.sh runs this on its copy of the interactive-music project. Which clip
# plays can only be heard, so a screenshot would look the same if Switch did
# nothing. Show the clip's number on the Switch button.
#
#   benchmarks/setup/interactive-music.sh PROJECT
set -euo pipefail

script="$1/Scene/switch_button.gd"
# An upstream change that drops what this reads fails here.
grep -qF 'AudioStreamPlaybackInteractive' "$script" || {
	echo "$script: no AudioStreamPlaybackInteractive" >&2
	exit 1
}
cat >>"$script" <<'GD'


func _process(_delta: float) -> void:
	if %AudioStreamPlayer.playing:
		var playback: AudioStreamPlaybackInteractive = %AudioStreamPlayer.get_stream_playback()
		text = "Switch (clip %d)" % playback.get_current_clip_index()
GD
