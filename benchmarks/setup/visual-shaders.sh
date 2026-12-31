#!/usr/bin/env bash
# fetch.sh runs this on its copy of the visual-shaders project. Its custom
# shader nodes are written for an older Godot: the current one does not parse
# a port name or type function whose match has no fallback. Add one to each.
#
#   benchmarks/setup/visual-shaders.sh PROJECT
set -euo pipefail

fixed=0
for script in "$1"/Scripts/CustomNodes/*.gd; do
	awk '
		function close_match() {
			if (matched) printf "\t\t_:\n\t\t\treturn %s\n", fallback
			matched = 0
			fallback = ""
		}
		/^[[:space:]]*$/ || /^func / { close_match() }
		/^func _get_(input|output)_port_name\(/ { fallback = "\"\"" }
		/^func _get_(input|output)_port_type\(/ { fallback = "VisualShaderNode.PORT_TYPE_SCALAR" }
		fallback != "" && /^\tmatch port:/ { matched = 1 }
		{ print }
		END { close_match() }
	' "$script" >"$script.new"
	cmp -s "$script" "$script.new" || fixed=$((fixed + 1))
	mv "$script.new" "$script"
done
# An upstream change that drops what this fixes fails here.
((fixed > 0)) || {
	echo "$1: no custom shader node needed a fallback" >&2
	exit 1
}

# One scene's node has a script that the repository does not have, so it
# never ran. Without the reference the scene loads with no error.
scene="$1/Scenes/ShaderDemos/VoronoiLava.tscn"
grep -qF 'path="res://Scripts/Dissolve.gd"' "$scene" || {
	echo "$scene: no reference to the missing script" >&2
	exit 1
}
sed -e '/path="res:\/\/Scripts\/Dissolve\.gd"/d' \
	-e '/^script = ExtResource("2_5b6c0")/d' "$scene" >"$scene.new"
mv "$scene.new" "$scene"

# The camera frames only the first two of the five demos in the row. Move it
# to their middle and back, keeping its angle, so verify sees all of them.
main="$1/Scenes/Main Scene.tscn"
grep -qF '0.914819, 0, 1, 1.32606)' "$main" || {
	echo "$main: the camera is not where it was" >&2
	exit 1
}
sed -e 's/0\.914819, 0, 1, 1\.32606)$/0.914819, 8, 3.7, 6.3)/' "$main" >"$main.new"
mv "$main.new" "$main"
