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
# That one may be out already, and then this build leads to the one after it. Git does not know: the workflow "Release" makes
# the tag at GitHub, maybe weeks after the push. So this asks the page that leads to the newest release, and needs no account.
page=$(curl -fs --max-time 20 -o /dev/null -w '%{redirect_url}' https://github.com/nhatprx/vps-controller/releases/latest) || page=
case $page in
  */releases/tag/v*) out=${page##*/v} ;;
  */releases) out= ;; # there is none yet
  *)
    out=$version
    echo "GitHub did not say which version is out, so this build counts as newer than $version." >&2
    echo "If $version is not out yet, the dashboard will not offer it. Deploy again later, and it will." >&2
    ;;
esac
# This clone can also be older than the newest release.
newest=$(printf '%s\n' "$version" "$out" | sort -t . -k 1,1n -k 2,2n -k 3,3n | tail -n 1)
if [ "$newest" = "$out" ]; then
  version=${out%.*}.$((${out##*.} + 1))
fi
echo "$version-dev.$(date -u +%Y%m%d%H%M)" # in UTC, so that it never goes back
