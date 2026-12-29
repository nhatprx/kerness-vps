#!/bin/sh
# Builds a new version into bin/release: the installer for Windows, and the signed update for VPSs that are there already.
# With --publish it also puts both on GitHub: deploy/release.sh --publish
# deploy/notes.txt says what is new, in simple English, one change per line. The owner reads it before updating.
# The key for signing is made once, see cmd/vps-release.
set -eu
publish=${1:-}
set -- # below, for the options of tar
cd "$(dirname "$0")/.."
repo=nhatprx/vps-setup
payload=cmd/vps-setup/payload
version=$(date -u +%Y.%m.%d-%H%M) # in UTC, so that it never goes back
build() { go build -trimpath -ldflags="-s -w -X vps-control/internal/update.Version=$version -X vps-control/internal/release.Version=$version -X main.version=$version" "$@"; }

go build -o bin/vps-release ./cmd/vps-release # now, since GOOS below stays set in some shells
bin/vps-release check
npm ci --silent
npm run build
find $payload -type f ! -name README -delete
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 build -o $payload/vps-control ./cmd/vps-control
cp deploy/install.sh deploy/*.service $payload/
rm -rf bin/release
mkdir -p bin/release
# Only plain files with plain names, and nothing about this computer.
if tar --version | grep -q GNU; then
  set -- "$@" --owner=0 --group=0 --numeric-owner --mode=u=rwX,go=rX
else # macOS
  set -- "$@" --no-xattrs --uid 0 --gid 0 --uname '' --gname ''
fi
(cd $payload && COPYFILE_DISABLE=1 tar "$@" -czf - vps-control install.sh *.service) >bin/release/vps.tar.gz
bin/vps-release sign "$version" amd64 bin/release/vps.tar.gz deploy/notes.txt bin/release/vps.json
for program in vps-agent vps-connect; do GOOS=windows GOARCH=amd64 build -o $payload/$program.exe ./cmd/$program; done
GOOS=windows GOARCH=amd64 build -o bin/release/vps-setup.exe ./cmd/vps-setup

# The script knows the checksum, so a damaged or exchanged program never starts.
sum=$(shasum -a 256 bin/release/vps-setup.exe | cut -d' ' -f1)
sed -e "s/@VERSION@/$version/" -e "s/@SHA256@/$sum/" deploy/public/cai.ps1 >bin/release/cai.ps1
cp deploy/public/README.md bin/release/
echo "Made version $version in bin/release. The owner will read:"
sed 's/^/  /' deploy/notes.txt
[ "$publish" = --publish ] || exit 0

out=$(mktemp -d)
trap 'rm -rf "$out"' EXIT
gh repo clone "$repo" "$out" -- --quiet
# The program goes first: the script must never point at a file that is not there yet.
if ! git -C "$out" rev-parse --quiet --verify HEAD >/dev/null; then
  cp bin/release/README.md "$out/"
  git -C "$out" add README.md
  git -C "$out" commit --quiet -m "Add README"
  git -C "$out" push --quiet origin HEAD:main
fi
gh release create "$version" bin/release/vps-setup.exe --repo "$repo" --title "$version" --notes "SHA-256: $sum"
cp bin/release/cai.ps1 bin/release/README.md "$out/"
git -C "$out" add -A
git -C "$out" commit --quiet -m "Release $version"
git -C "$out" push --quiet origin HEAD:main

# A VPS gets its update with git, which a deploy key opens while the repository is private. Each file is alone in a
# commit without a history, so a VPS only loads what it needs: all versions stay as tags, and the branch has the newest.
alone() {
  blob=$(git -C "$out" hash-object -w --no-filters "$PWD/bin/release/$1")
  tree=$(printf '100644 blob %s\t%s\n' "$blob" "$1" | git -C "$out" mktree)
  git -C "$out" commit-tree -m "$1 of $version" "$tree"
}
archive=$(alone vps.tar.gz)
manifest=$(alone vps.json)
git -C "$out" push --quiet --atomic origin "$archive:refs/tags/vps-$version" "+$manifest:refs/heads/vps-latest"
echo "Published $version. VPSs see it within 6 hours, or after "Check now" on the page Settings."
echo "For a new VPS: vps-setup.exe from https://github.com/$repo/releases, or if the repository is public: irm https://raw.githubusercontent.com/$repo/main/cai.ps1 | iex"
