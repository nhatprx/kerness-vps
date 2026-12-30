#!/bin/sh
# Puts together what a release has of Agent Pool: stage.sh TARGET [NODE_MODULES]
# TARGET must not exist yet. The font of the page comes from the packages of the dashboard, so that there is one copy of it to keep up to date.
set -eu
here=$(cd "$(dirname "$0")" && pwd)
target=$1 modules=${2:-$here/../node_modules}
font=$modules/@fontsource/questrial

[ -f "$font/LICENSE" ] || { echo "stage.sh: no font in $modules. Run npm ci first." >&2; exit 1; }
left=$(find "$here" -name node_modules -prune -o \( -name '*.rej' -o -name '*.orig' -o -type l \) -print)
[ -z "$left" ] || { echo "stage.sh: these must not be in a release:" "$left" >&2; exit 1; }

mkdir "$target"
# No version of VPS Control in here: an update restarts Agent Pool when one of these files has changed, and only then.
cp -R "$here/src" "$here/engine" "$here/assets" "$here/package.json" "$target/"
mkdir -p "$target/node_modules/@fontsource/questrial/files"
cp "$font/LICENSE" "$target/node_modules/@fontsource/questrial/"
for letters in latin latin-ext vietnamese; do
  cp "$font/files/questrial-$letters-400-normal.woff2" "$target/node_modules/@fontsource/questrial/files/"
done
