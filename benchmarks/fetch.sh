#!/usr/bin/env bash
# Fetches every project in projects.tsv at its pinned commit and copies it to
# DEST/projects/<name>, after checking that the repository's own license file
# at that commit is the MIT license. A project that needs a change to be a
# benchmark has a script for it, setup/<name>.sh, run on the copy. Nothing
# fetched is committed to gdslim.
#
#   benchmarks/fetch.sh [DEST]        DEST defaults to .cache/benchmarks
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
dest="${1:-$here/../.cache/benchmarks}"
mkdir -p "$dest/src" "$dest/projects"
dest="$(cd "$dest" && pwd)"

rows() { grep -v -e '^#' -e '^[[:space:]]*$' "$here/projects.tsv"; }

# The MIT license's grant and disclaimer, however the lines are wrapped.
is_mit() {
	local text
	text="$(tr -s '[:space:]' ' ' <"$1")"
	[[ "$text" == *"Permission is hereby granted, free of charge, to any person obtaining a copy of this software"* &&
		"$text" == *'THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND'* ]]
}

# One shallow, sparse checkout per repository and commit.
rows | cut -f2,3 | sort -u | while IFS=$'\t' read -r repo commit; do
	src="$dest/src/$(basename "$repo")-${commit:0:12}"
	dirs="$(rows | awk -F'\t' -v r="$repo" -v c="$commit" '$2 == r && $3 == c { print $4 }')"
	if [[ ! -d "$src/.git" ]]; then
		git init -q "$src"
		git -C "$src" remote add origin "$repo"
	fi
	git -C "$src" fetch -q --depth 1 --filter=blob:none origin "$commit"
	if grep -qx '\.' <<<"$dirs"; then
		git -C "$src" sparse-checkout disable
	else
		# shellcheck disable=SC2086 # one folder per word
		git -C "$src" sparse-checkout set $dirs
	fi
	git -C "$src" -c advice.detachedHead=false checkout -q --force FETCH_HEAD
	license="$(find "$src" -maxdepth 1 \( -iname 'LICENSE*' -o -iname 'COPYING*' \) | head -n 1)"
	if [[ -z "$license" ]] || ! is_mit "$license"; then
		echo "$repo at $commit: no MIT license file at the root" >&2
		exit 1
	fi
	echo "$repo at ${commit:0:12}: $(basename "$license") is MIT" >&2
done

rows | while IFS=$'\t' read -r name repo commit dir _; do
	src="$dest/src/$(basename "$repo")-${commit:0:12}/$dir"
	rm -rf "${dest:?}/projects/$name"
	mkdir -p "$dest/projects/$name"
	(cd "$src" && tar --exclude=.git -cf - .) | tar -xf - -C "$dest/projects/$name"
	if [[ -f "$here/setup/$name.sh" ]]; then
		bash "$here/setup/$name.sh" "$dest/projects/$name" </dev/null
	fi
	printf '%s\t%s\n' "$name" "$dest/projects/$name"
done
