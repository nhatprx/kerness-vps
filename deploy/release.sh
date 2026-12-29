#!/bin/sh
# Builds the installer for Windows into bin/release. With --publish it also puts it on GitHub: deploy/release.sh --publish
set -eu
cd "$(dirname "$0")/.."
repo=nhatprx/vps-setup
payload=cmd/vps-setup/payload
version=$(date +%Y.%m.%d-%H%M)
build() { go build -trimpath -ldflags='-s -w' "$@"; }

npm ci --silent
npm run build
find $payload -type f ! -name README -delete
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 build -o $payload/vps-control ./cmd/vps-control
for program in vps-agent vps-connect; do GOOS=windows GOARCH=amd64 build -o $payload/$program.exe ./cmd/$program; done
cp deploy/install.sh deploy/*.service $payload/
rm -rf bin/release
mkdir -p bin/release
GOOS=windows GOARCH=amd64 build -o bin/release/vps-setup.exe ./cmd/vps-setup

# The script knows the checksum, so a damaged or exchanged program never starts.
sum=$(shasum -a 256 bin/release/vps-setup.exe | cut -d' ' -f1)
sed -e "s/@VERSION@/$version/" -e "s/@SHA256@/$sum/" deploy/public/cai.ps1 >bin/release/cai.ps1
cp deploy/public/README.md bin/release/
echo "Đã tạo bin/release, phiên bản $version"
[ "${1:-}" = --publish ] || exit 0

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
echo "Dòng lệnh cài: irm https://raw.githubusercontent.com/$repo/main/cai.ps1 | iex"
