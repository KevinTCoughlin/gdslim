#!/usr/bin/env bash
# Run without an Android SDK or a phone.
set -euo pipefail
here=$(dirname "$0")
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
export ADB=$tmp/adb APKANALYZER=$tmp/apkanalyzer PATH=$tmp:$PATH
export calls=$tmp/calls
echo '{"platform":"android","android":{"package":"org.test.gdslim"}}' >"$tmp/build.json"
printf '#!/bin/sh\nexit 0\n' >"$tmp/sleep"
cat >"$APKANALYZER" <<'FAKE'
#!/bin/bash
if [[ $scenario == stale && $3 == */slim/* ]]; then echo org.other; else echo org.test.gdslim; fi
FAKE
cat >"$ADB" <<'FAKE'
#!/bin/bash
echo "$*" >>"$calls"
case "$*" in
	"install -R "*/slim/game.apk) [[ $scenario != slimfailed ]] ;;
	"install -R "*) [[ $scenario != failed ]] ;;
	install*) exit 1 ;;
	"shell pm list packages "*) if [[ $scenario == offline ]]; then exit 1; fi ;;
	"shell monkey "*) if [[ $scenario == signal ]]; then kill -TERM "$PPID"; fi ;;
	"shell dumpsys window"|"shell dumpsys window displays")
		echo "  Display: mDisplayId=0 (organized)"
		echo 'mFocusedApp=ActivityRecord{abc u0 org.test.gdslim/.Main}'
		if [[ $scenario == locked ]]; then echo isKeyguardShowing=true; else echo isKeyguardShowing=false; fi
		if [[ $scenario == dialog || $scenario == secondary ]]; then
			echo 'mCurrentFocus=Window{abc u0 orgXtestXgdslim/.Dialog}'
		else
			echo 'mCurrentFocus=Window{abc u0 org.test.gdslim/.Main}'
		fi
		if [[ $scenario != nosize ]]; then echo '    init=1080x2400 cur=2400x1080'; fi
		echo '  Display: mDisplayId=1'
		echo '    init=800x600 cur=800x600'
		if [[ $scenario == secondary ]]; then echo 'mCurrentFocus=Window{abc u0 org.test.gdslim/.Main}'; fi ;;
	"logcat "*)
		if [[ $scenario == nolog ]]; then exit 1; fi
		if [[ $scenario == lookalike_err ]] && grep -q 'slim/game.apk' "$calls"; then
			echo "12-27 10:00:00.123   999   999 E AndroidRuntime: FATAL EXCEPTION: orgXtestXgdslim"
		elif [[ $scenario == multipid_err ]] && grep -q 'slim/game.apk' "$calls"; then
			echo "12-27 10:00:00.123   456   456 E Godot: ERROR: boom"
		fi ;;
	"shell pidof "*)
		if [[ $scenario == multipid_err ]]; then echo "123 456"; else echo 123; fi ;;
	"exec-out screencap -p") echo screenshot ;;
esac
FAKE
chmod +x "$ADB" "$APKANALYZER" "$tmp/sleep"

check() {
	export scenario=$1
	local code=0
	: >"$calls"
	bash "$here/android-check.sh" "$tmp" 2 >"$tmp/log" 2>&1 || code=$?
	if [[ $code != "$2" || $(grep -c '^uninstall ' "$calls") != "$3" ||
		$(grep -c '^shell input tap ' "$calls") != "$4" ||
		$(grep -c '^exec-out screencap' "$calls") != "$5" ]]; then
		echo "unexpected result for $1 ($code)" >&2
		cat "$tmp/log" "$calls" >&2
		exit 1
	fi
}
check ok 0 2 6 2
for y in 360 540 720; do
	[[ $(grep -cx "shell input tap 1200 $y" "$calls") == 2 ]]
done
check dialog 4 2 0 0
check locked 4 2 0 0
check failed 1 0 0 0
check offline 1 0 0 0
check stale 1 0 0 0
check slimfailed 3 1 3 1
check nolog 4 2 6 2
check nosize 1 1 0 0
check signal 143 1 0 0
check secondary 4 2 0 0
check lookalike_err 0 2 6 2
check multipid_err 3 2 6 2
