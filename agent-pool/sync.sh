#!/bin/sh
# Brings later changes of the original Agent Pool into this folder: sync.sh PATH_OF_ITS_REPOSITORY NEW_COMMIT
# UPSTREAM.md says which commit this copy is from and which files it has. The other repository is only read.
set -eu
[ $# = 2 ] || { echo "Usage: sync.sh PATH_OF_ITS_REPOSITORY NEW_COMMIT" >&2; exit 2; }
here=$(cd "$(dirname "$0")" && pwd)
from=$1
value() { sed -n "s/^$1: //p" "$here/UPSTREAM.md"; }
old=$(value commit)
new=$(git -C "$from" rev-parse --verify --quiet "$2^{commit}") || { echo "sync.sh: $2 is not a commit there" >&2; exit 1; }

[ -z "$(git -C "$here" status --porcelain -- .)" ] || { echo "sync.sh: commit or undo your changes in this folder first" >&2; exit 1; }
git -C "$from" merge-base --is-ancestor "$old" "$new" || { echo "sync.sh: $new does not follow after $old" >&2; exit 1; }

set -f    # the patterns are for git, not for this shell
paths=$(value take)
for name in $(value leave); do paths="$paths :(exclude)$name"; done
patch=$(mktemp)
trap 'rm -f "$patch"' EXIT
# The settings of whoever runs this must not change the form of the patch.
git -C "$from" diff --no-ext-diff --no-textconv --no-color --no-renames --binary --src-prefix=a/ --dst-prefix=b/ "$old" "$new" -- $paths > "$patch"

root=$(git -C "$here" rev-parse --show-toplevel)
folder=$(git -C "$here" rev-parse --show-prefix)
if [ -s "$patch" ]; then
  git -C "$root" -c core.autocrlf=false apply --whitespace=nowarn --reject --directory="${folder%/}" "$patch" || true
fi
sed "s/^commit: .*/commit: $new/" "$here/UPSTREAM.md" > "$patch"
cat "$patch" > "$here/UPSTREAM.md"

echo
echo "This copy is now at $new. Not applied, to settle by hand:"
find "$here" -name '*.rej' | sed 's/^/  /'
echo "New there and not taken:"
git -C "$from" diff --name-only --no-renames --diff-filter=A "$old" "$new" > "$patch"
taken=$(git -C "$from" diff --name-only --no-renames --diff-filter=A "$old" "$new" -- $paths)
printf '%s\n' "$taken" | grep -Fvxf - "$patch" | sed 's/^/  /' || true
echo "Now follow UPSTREAM.md."
