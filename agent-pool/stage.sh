#!/bin/sh
# Puts together what a release has of Agent Pool: stage.sh TARGET VERSION [NODE_MODULES]
# TARGET must not exist yet. The font of the page comes from the packages of the dashboard, so that there is one copy of it to keep up to date.
set -eu
here=$(cd "$(dirname "$0")" && pwd)
target=$1 version=$2 modules=${3:-$here/../node_modules}
font=$modules/@fontsource/questrial

case $version in *[!0-9A-Za-z.-]*|'') echo "stage.sh: not a version: $version" >&2; exit 1 ;; esac
[ -f "$font/LICENSE" ] || { echo "stage.sh: no font in $modules. Run npm ci first." >&2; exit 1; }
left=$(find "$here" -name node_modules -prune -o \( -name '*.rej' -o -name '*.orig' -o -type l \) -print)
[ -z "$left" ] || { echo "stage.sh: these must not be in a release:" "$left" >&2; exit 1; }

mkdir "$target"
cp -R "$here/src" "$here/engine" "$here/assets" "$target/"
# One version to see: that of VPS Control. Agent Pool's own is in UPSTREAM.md.
sed "s/^  \"version\": \".*\",\$/  \"version\": \"$version\",/" "$here/package.json" > "$target/package.json"
mkdir -p "$target/node_modules/@fontsource/questrial/files"
cp "$font/LICENSE" "$target/node_modules/@fontsource/questrial/"
for letters in latin latin-ext vietnamese; do
  cp "$font/files/questrial-$letters-400-normal.woff2" "$target/node_modules/@fontsource/questrial/files/"
done
