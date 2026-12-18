#!/usr/bin/env bash
# The Android benchmarks: fetches every project in android.tsv at its pinned
# commit, checks its license file is MIT, builds its Rust GDExtension (for
# this machine, which the editor's import loads, and for Android arm64),
# and runs gdslim build -platform android with the project's own Android
# preset, under a scratch application id. Prints one row per project, tab-
# separated, as in android-results.tsv: the official, baseline and slim
# APKs in bytes, raw and brotli, then each APK's engine library, then how
# build.json splits the saving (brotli): toolchain and flags, profile, rest.
#
#   benchmarks/android.sh [DEST] > benchmarks/android-results.tsv
#
# Each build writes into DEST/android/<name>/ (default DEST:
# .cache/benchmarks). Nothing
# fetched is committed to gdslim.
#
# GDSLIM names gdslim (default: gdslim on PATH) and GODOT the editor;
# gdslim build's own variables (GODOT_SRC, SCONS, ANDROID_HOME, GDSLIM_CACHE)
# and the flags in BUILD_FLAGS go to every build. KEYSTORE is the keystore
# the release exports are signed with (default: ~/.android/debug.keystore,
# alias androiddebugkey, password android). Needs cargo with the
# aarch64-linux-android target, the NDK Godot builds with, jq and brotli.
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
dest="${1:-$here/../.cache/benchmarks}"
mkdir -p "$dest/android-src" "$dest/android"
dest="$(cd "$dest" && pwd)"
gdslim="${GDSLIM:-gdslim}"
godot="${GODOT:-godot}"
sdk="${ANDROID_HOME:?set ANDROID_HOME to the Android SDK}"
ndk="$(sed -n 's/^ *return "\([0-9.]*\)"$/\1/p' <(grep -A1 'def get_ndk_version' "${GODOT_SRC:?set GODOT_SRC to the Godot source tree}/platform/android/detect.py"))"
clang="$sdk/ndk/$ndk/toolchains/llvm/prebuilt/linux-x86_64/bin"
keystore="${KEYSTORE:-$HOME/.android/debug.keystore}"
export GODOT_ANDROID_KEYSTORE_RELEASE_PATH="$keystore"
export GODOT_ANDROID_KEYSTORE_RELEASE_USER="${KEYSTORE_USER:-androiddebugkey}"
export GODOT_ANDROID_KEYSTORE_RELEASE_PASSWORD="${KEYSTORE_PASSWORD:-android}"

# The MIT license's grant and disclaimer, however the lines are wrapped.
is_mit() {
	local text
	text="$(tr -s '[:space:]' ' ' <"$1")"
	[[ "$text" == *"Permission is hereby granted, free of charge, to any person obtaining a copy of this software"* &&
		"$text" == *'THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND'* ]]
}

printf 'project\tofficial_raw\tofficial_brotli\tbaseline_raw\tbaseline_brotli\tslim_raw\tslim_brotli\tofficial_engine\tbaseline_engine\tslim_engine\tsaved_brotli\ttoolchain_brotli\tprofile_brotli\trest_brotli\n'
grep -v -e '^#' -e '^[[:space:]]*$' "$here/android.tsv" | while IFS=$'\t' read -r name repo commit package lib preset id _; do
	src="$dest/android-src/$name-${commit:0:12}"
	if [[ ! -d "$src/.git" ]]; then
		git init -q "$src"
		git -C "$src" remote add origin "$repo"
	fi
	git -C "$src" fetch -q --depth 1 origin "$commit"
	git -C "$src" -c advice.detachedHead=false checkout -q --force FETCH_HEAD
	license="$(find "$src" -maxdepth 1 \( -iname 'LICENSE*' -o -iname 'COPYING*' \) | head -n 1)"
	if [[ -z "$license" ]] || ! is_mit "$license"; then
		echo "$repo at $commit: no MIT license file at the root" >&2
		exit 1
	fi
	echo "$repo at ${commit:0:12}: $(basename "$license") is MIT" >&2
	# The project builds its own extension; gdslim reads the Android one.
	(
		cd "$src"
		cargo build -q -p "$package"
		cargo build -q -p "$package" --release --target aarch64-linux-android \
			--config "target.aarch64-linux-android.linker=\"$clang/aarch64-linux-android24-clang\""
		"$clang/llvm-strip" --strip-debug "target/aarch64-linux-android/release/$lib"
	) >&2
	# gdslim copies the project it builds: only the two libraries of the
	# cargo target folder, not the gigabytes of intermediate files.
	project="$dest/android/$name-project"
	rm -rf "$project"
	mkdir -p "$project"
	(cd "$src" && tar --exclude=.git --exclude=./target -cf - .) | tar -xf - -C "$project"
	mkdir -p "$project/target/debug" "$project/target/aarch64-linux-android/release"
	cp "$src/target/debug/$lib" "$project/target/debug/"
	cp "$src/target/aarch64-linux-android/release/$lib" "$project/target/aarch64-linux-android/release/"
	out="$dest/android/$name"
	# shellcheck disable=SC2086 # BUILD_FLAGS is a list of flags
	"$gdslim" build -platform android -editor "$godot" -export-preset "$preset" -android-package "$id" \
		${BUILD_FLAGS:-} -o "$out" "$project" >/dev/null 2>"$out.build.log" || {
		echo "$name: build failed, see $out.build.log" >&2
		continue
	}
	jq -r --arg name "$name" '[$name,
		.sizes.official.raw, .sizes.official.brotli, .sizes.baseline.raw, .sizes.baseline.brotli, .sizes.slim.raw, .sizes.slim.brotli,
		.android.official.engine_size, .android.baseline.engine_size, .android.slim.engine_size,
		.sizes.saved.brotli, .sizes.toolchain.brotli, .sizes.profile.brotli, .sizes.excludes.brotli] | @tsv' "$out/build.json"
done
