#!/usr/bin/env bash
# Runs the baseline and the slim APK of a `gdslim build -platform android`
# on the attached phone, one after the other, and refuses the slim one if it
# does not behave like the baseline: it must install, start, stay alive for
# the session, and log no crash and no error the baseline does not log.
#
#   benchmarks/android-check.sh <build output folder> [seconds]
#
# It is the check a `gdslim verify -platform android` would make, as a
# script. What it does not do: compare what is drawn (a screenshot of each
# run is saved for a person to look at, when the screen is unlocked).
#
# Safety, since the phone is someone's own:
#   - the build's application id must end in .gdslim (build with
#     -android-package <the game's id>.gdslim) and must not be installed:
#     the script never installs over, clears or removes any other app;
#   - it changes no setting, sends no key but the taps of the session into
#     its own app, and never unlocks the phone: when the keyguard is up, the
#     app starts behind it and draws nothing, the taps are skipped, and the
#     result says so (exit 4 if nothing else failed);
#   - it reads the log with `adb logcat -d` only, and uninstalls its own app
#     after each run, also when it fails.
#
# Exit status: 0 accepted, 3 refused, 4 inconclusive (the app could not stay
# in front or the session could not be completed), 1 could not run.
#
# Needs adb, apkanalyzer (Android SDK command-line tools) and jq. The
# phone is the one adb talks to (ANDROID_SERIAL picks one of several).
set -euo pipefail

out=${1:?usage: android-check.sh <gdslim build output folder> [seconds]}
seconds=${2:-20}
adb=${ADB:-}
if [ -z "$adb" ]; then
	if [ -x "${ANDROID_HOME:-}/platform-tools/adb" ]; then adb=$ANDROID_HOME/platform-tools/adb; else adb=adb; fi
fi
report=$out/build.json
[ -f "$report" ] || { echo "error: no $report: run gdslim build -platform android first" >&2; exit 1; }
[ "$(jq -r .platform "$report")" = android ] || { echo "error: $report is not an Android build" >&2; exit 1; }
pkg=$(jq -r .android.package "$report")
case "$pkg" in
*.gdslim) ;;
*) echo "error: the build's application id is $pkg: build with -android-package <id>.gdslim, so the check never touches the game itself" >&2; exit 1 ;;
esac
# Check the APKs themselves before installing either. A stale report must
# never select the package to uninstall.
analyzer=${APKANALYZER:-${ANDROID_HOME:-}/cmdline-tools/latest/bin/apkanalyzer}
[ -x "$analyzer" ] || analyzer=apkanalyzer
for variant in baseline slim; do
	apk=$out/$variant/game.apk
	actual=$("$analyzer" manifest application-id "$apk")
	if [ "$actual" != "$pkg" ]; then
		echo "error: $apk declares $actual, expected $pkg" >&2
		exit 1
	fi
done
results=$out/android-check
rm -rf "$results" && mkdir -p "$results"

sh() { "$adb" shell "$@" </dev/null | tr -d '\r'; }
# Each command's output is read whole before it is searched: grep -q on a
# pipe could end the command early and, with pipefail, read as "not found".
installed() {
	local list
	list=$(sh pm list packages "$pkg") || { echo "error: cannot list installed packages" >&2; exit 1; }
	grep -Fqx "package:$pkg" <<<"$list"
}
# Only a focused window of this exact package may receive input or be
# captured. A focused activity can sit behind the lock screen or a dialog.
in_front() {
	local window
	window=$(sh dumpsys window displays) || return 1
	[[ "$window" == *isKeyguardShowing=false* && "$window" != *isKeyguardShowing=true* ]] || return 1
	# Input and screencap use the default display. Another display can
	# have a focused game window while a dialog covers the phone.
	awk -v app="$pkg/" '
		/Display: mDisplayId=/ { primary = ($2 == "mDisplayId=0") }
		primary && /mCurrentFocus=/ {
			for (i = 1; i <= NF; i++) if (index($i, app) == 1) found = 1
		}
		END { exit !found }' <<<"$window"
}
cleanup() {
	"$adb" uninstall "$pkg" >/dev/null
}
"$adb" start-server >/dev/null 2>&1 || true
"$adb" get-state >/dev/null 2>&1 || { echo "error: adb sees no phone" >&2; exit 1; }
if installed; then
	echo "error: $pkg is already installed on the phone: not this script's to replace or remove" >&2
	exit 1
fi
# The crashes and errors a missing engine class or module shows up as.
crash='FATAL EXCEPTION|Fatal signal|SIGSEGV|SIGABRT|SIGILL|SIGBUS|Process .* has died|ANR in|UnsatisfiedLinkError|java\.lang\.[A-Za-z]*Error'
interrupted=no

run() {
	local name=$1 apk=$out/$1/game.apk dir=$results/$1 since pid status=ok focused=yes
	mkdir -p "$dir"
	: >"$dir/errors.txt"
	echo "== $name: $apk"
	since=$(sh date "'+%m-%d %H:%M:%S.000'")
	if ! "$adb" install -R "$apk" >"$dir/install.txt" 2>&1; then
		echo "  install failed: $(tail -1 "$dir/install.txt")"
		echo "install failed" >"$dir/status"
		return
	fi
	# Arm cleanup only for an installation we own, including on early exit.
	trap cleanup EXIT
	trap 'exit 130' INT
	trap 'exit 143' TERM
	trap 'exit 129' HUP
	sh monkey -p "$pkg" -c android.intent.category.LAUNCHER 1 >"$dir/launch.txt" 2>&1 || true
	local half=$((seconds / 2))
	sleep "$half"
	if in_front; then
		# A short session: taps down the middle of the screen, into this app
		# only (it is the one in front).
		local size w h
		# wm size reports natural orientation even for a landscape game.
		size=$(sh dumpsys window displays | awk '
			/Display: mDisplayId=/ { primary = ($2 == "mDisplayId=0") }
			primary && / cur=/ {
				for (i = 1; i <= NF; i++) if ($i ~ /^cur=[0-9]+x[0-9]+$/) {
					split(substr($i, 5), dims, "x")
					print dims[1], dims[2]
				}
			}')
		[[ $size =~ ^[0-9]+[[:space:]][0-9]+$ ]] || { echo "error: cannot read screen dimensions" >&2; exit 1; }
		w=${size% *} h=${size#* }
		for y in 2 3 4; do
			if in_front; then
				sh input tap $((w / 2)) $((h * y / 6)) || focused=no
			else
				focused=no
				break
			fi
			sleep 1
		done
		if [ "$focused" = yes ] && in_front; then
			"$adb" exec-out screencap -p >"$dir/screen.png" 2>/dev/null </dev/null || focused=no
			[ -s "$dir/screen.png" ] || focused=no
		else
			focused=no
		fi
	else
		focused=no
	fi
	sleep $((seconds - half))
	in_front || focused=no
	if [ "$focused" = no ]; then interrupted=yes; fi
	pid=$(sh pidof "$pkg" || true)
	sh dumpsys gfxinfo "$pkg" >"$dir/gfxinfo.txt" 2>&1 || true
	if ! "$adb" logcat -d -T "$since" >"$dir/logcat-all.txt" 2>/dev/null </dev/null; then
		interrupted=yes
	fi
	# This app's lines: by its process id, and whatever names the package.
	local pkg_re pid_re
	pkg_re=$(printf '%s' "$pkg" | sed 's/[][\.^$*+?(){}|]/\\&/g')
	pid_re=$(printf '%s\n' "$pid" | tr -s '[:space:]' '\n' | grep -E '^[0-9]+$' | paste -sd'|' - || true)
	if [ -n "$pid_re" ]; then
		grep -E "^[0-9-]+ +[0-9:.]+ +($pid_re) +|$pkg_re" "$dir/logcat-all.txt" >"$dir/logcat.txt" || true
	else
		grep -E "$pkg_re|godot|Godot" "$dir/logcat-all.txt" >"$dir/logcat.txt" || true
	fi
	rm -f "$dir/logcat-all.txt"
	# Godot's own errors, without the timestamps and process ids that differ
	# from run to run.
	grep -E ' E godot *:| E Godot *:|ERROR:|SCRIPT ERROR|USER ERROR' "$dir/logcat.txt" |
		sed -E 's/^[0-9-]+ +[0-9:.]+ +[0-9]+ +[0-9]+ +//' | sort -u >"$dir/errors.txt" || true
	grep -E "$crash" "$dir/logcat.txt" >"$dir/crashes.txt" || true
	local frames
	frames=$(sed -n 's/^Total frames rendered: \([0-9]*\).*/\1/p' "$dir/gfxinfo.txt" | head -1)
	[ -n "$pid" ] || status="not running after ${seconds} s"
	[ ! -s "$dir/crashes.txt" ] || status="crashed"
	{
		echo "status: $status"
		echo "focused: $focused"
		echo "running after ${seconds} s: $([ -n "$pid" ] && echo yes || echo no)"
		echo "frames (gfxinfo): ${frames:-unknown}"
		echo "godot errors: $(wc -l <"$dir/errors.txt")"
		echo "crash lines: $(wc -l <"$dir/crashes.txt")"
	} | tee "$dir/summary.txt" | sed 's/^/  /'
	echo "$status" >"$dir/status"
	cleanup
	trap - EXIT INT TERM HUP
}

run baseline
[ "$(cat "$results/baseline/status")" = ok ] || { echo "error: the baseline APK did not run ($(cat "$results/baseline/status"))" >&2; exit 1; }
run slim
if installed; then
	echo "error: $pkg is still installed; remove it with: adb uninstall $pkg" >&2
	exit 1
fi

verdict=accepted code=0
reasons=()
[ "$(cat "$results/slim/status")" = ok ] || reasons+=("the slim APK: $(cat "$results/slim/status")")
comm -13 "$results/baseline/errors.txt" "$results/slim/errors.txt" >"$results/slim-only-errors.txt"
if [ -s "$results/slim-only-errors.txt" ]; then
	reasons+=("the slim APK logs $(wc -l <"$results/slim-only-errors.txt") error(s) the baseline does not (android-check/slim-only-errors.txt)")
fi
if [ ${#reasons[@]} -gt 0 ]; then
	verdict=refused code=3
elif [ "$interrupted" = yes ]; then
	verdict="inconclusive: could not complete the session. Keep the phone unlocked and the game in front, then run again" code=4
fi
{
	echo "package: $pkg"
	echo "seconds: $seconds"
	echo "verdict: $verdict"
	for r in "${reasons[@]:-}"; do [ -z "$r" ] || echo "reason: $r"; done
} | tee "$results/verdict.txt"
exit $code
