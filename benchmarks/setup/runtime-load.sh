#!/usr/bin/env bash
# fetch.sh runs this on its copy of the runtime-load project. The demo's
# sample files sit in a folder the editor ignores, so a Web export holds none
# of them and a browser has nothing to open. Pack each one as it is ("keep"),
# as a game that loads its own raw files would. The editor does not list some
# kinds (.bin, .zip, .txt) whatever their import says, so baseline.sh also
# reads include_filter.txt for the preset it adds.
#
#   benchmarks/setup/runtime-load.sh PROJECT
set -euo pipefail

examples="$1/examples"
rm "$examples/.gdignore"
find "$examples" -type f ! -name '*.import' -print0 | while IFS= read -r -d '' file; do
	printf '[remap]\n\nimporter="keep"\n' >"$file.import"
done
printf 'examples/*\n' >"$1/include_filter.txt"
