#!/usr/bin/env bash
# What a phone downloads of an Android App Bundle: runs bundletool on each
# AAB as an app store does (build-apks, then get-size total) and prints one
# row per bundle and ABI, tab-separated: the bundle, its size in bytes, the
# ABI, and the smallest and the largest download of a device with that ABI,
# in bytes. The download is the split APKs the device gets, compressed as
# bundletool estimates a store serves them (gzip of each APK).
#
#   benchmarks/bundle-size.sh out/official/game.aab out/baseline/game.aab out/slim/game.aab
#
# BUNDLETOOL is the bundletool-all jar (github.com/google/bundletool), or
# BUNDLETOOL_CP a class path that holds bundletool and what it depends on,
# such as the jars Gradle's Android plugin has in ~/.gradle/caches (the
# plugin builds bundles with it). ANDROID_HOME is the Android SDK, for
# aapt2. KEYSTORE signs the APKs (default: ~/.android/debug.keystore, alias
# androiddebugkey, password android); the signature is part of a download.
# Needs java.
set -euo pipefail

sdk="${ANDROID_HOME:?set ANDROID_HOME to the Android SDK}"
aapt2="$(find "$sdk/build-tools" -maxdepth 2 -name aapt2 | sort -V | tail -n 1)"
[[ -x "$aapt2" ]] || { echo "no aapt2 under $sdk/build-tools" >&2; exit 1; }
keystore="${KEYSTORE:-$HOME/.android/debug.keystore}"
if [[ -n "${BUNDLETOOL:-}" ]]; then
	tool=(java -jar "$BUNDLETOOL")
elif [[ -n "${BUNDLETOOL_CP:-}" ]]; then
	tool=(java -cp "$BUNDLETOOL_CP" com.android.tools.build.bundletool.BundleToolMain)
else
	echo "set BUNDLETOOL to the bundletool-all jar, or BUNDLETOOL_CP to a class path with bundletool" >&2
	exit 1
fi
echo "bundletool $("${tool[@]}" version), $aapt2" >&2

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
printf 'bundle\tbundle_bytes\tabi\tdownload_min\tdownload_max\n'
for aab in "$@"; do
	apks="$work/$(basename "$(dirname "$aab")")-$(basename "$aab" .aab).apks"
	rm -f "$apks"
	"${tool[@]}" build-apks --bundle="$aab" --output="$apks" --aapt2="$aapt2" \
		--ks="$keystore" --ks-key-alias="${KEYSTORE_USER:-androiddebugkey}" \
		--ks-pass="pass:${KEYSTORE_PASSWORD:-android}" >&2
	# ABI,MIN,MAX with a header line.
	"${tool[@]}" get-size total --apks="$apks" --dimensions=ABI | tail -n +2 | while IFS=, read -r abi min max; do
		printf '%s\t%s\t%s\t%s\t%s\n' "$aab" "$(stat -c %s "$aab")" "$abi" "$min" "$max"
	done
done
