#!/usr/bin/env bash
# Builds the installable zip of the Pelican plugin: solidping-<version>.zip,
# holding the solidping/ folder without its tests. Needs jq and zip.
set -euo pipefail

here="$(cd "$(dirname "$0")" && pwd)"
out="${1:-$here/dist}"
mkdir -p "$out"
out="$(cd "$out" && pwd)"

version="$(jq -r .version "$here/solidping/plugin.json")"
zipfile="$out/solidping-$version.zip"

stage="$(mktemp -d)"
trap 'rm -rf "$stage"' EXIT

mkdir "$stage/solidping"
(cd "$here/solidping" && cp -R plugin.json LICENSE README.md config lang src "$stage/solidping/")
# The panel writes the install state under "meta": never ship it.
jq 'del(.meta)' "$here/solidping/plugin.json" >"$stage/solidping/plugin.json"
find "$stage" -name .DS_Store -delete

rm -f "$zipfile"
(cd "$stage" && zip -qr "$zipfile" solidping)
echo "$zipfile"
