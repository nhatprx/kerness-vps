#!/bin/sh
# Prints the version for a build that is not a release, as deploy.sh makes it: 1.2.0-dev.202612290930. It counts as newer
# than every release until now, and the next release replaces it.
# "deploy/version.sh patch", "minor" or "major" raises the version in package.json instead: that one is released next.
set -eu
cd "$(dirname "$0")/.."
case ${1:-} in
  '') ;;
  patch | minor | major)
    npm version "$1" --no-git-tag-version --ignore-scripts # also in package-lock.json
    echo "Now say in deploy/notes.txt what is new."
    exit
    ;;
  *) echo "Usage: deploy/version.sh [patch | minor | major]" >&2; exit 2 ;;
esac
version=$(node -p 'JSON.parse(fs.readFileSync("package.json")).version')
# That one may be out already, and then this build leads to the one after it. Without Git nobody knows, so it counts as out.
if ! git rev-parse --verify --quiet HEAD >/dev/null 2>&1 || git rev-parse --verify --quiet "refs/tags/v$version" >/dev/null; then
  version=${version%.*}.$((${version##*.} + 1))
fi
echo "$version-dev.$(date -u +%Y%m%d%H%M)" # in UTC, so that it never goes back
