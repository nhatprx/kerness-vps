#!/bin/sh
# Builds the installer for Windows from this folder: bin/release/vps-setup.exe
# It has everything inside that a VPS and its Windows computer need. It is not signed, and there is no update to it: for a
# newer version, get the newer code and build again.
set -eu
cd "$(dirname "$0")/.."
payload=cmd/vps-setup/payload
# Older than the version that it leads to. In UTC, so that it never goes back.
version=$(node -p 'JSON.parse(fs.readFileSync("package.json")).version')-dev.$(date -u +%Y%m%d%H%M)
build() {
  go build -trimpath -ldflags="-s -w -X vps-control/internal/update.Version=$version -X vps-control/internal/release.Version=$version -X main.version=$version" "$@"
}

npm ci --silent
npm run build
find $payload -type f ! -name README -delete
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 build -o $payload/vps-control ./cmd/vps-control
cp deploy/install.sh deploy/*.service $payload/
for program in vps-agent vps-connect; do GOOS=windows GOARCH=amd64 build -o $payload/$program.exe ./cmd/$program; done
mkdir -p bin/release
GOOS=windows GOARCH=amd64 build -o bin/release/vps-setup.exe ./cmd/vps-setup
echo "Made version $version: bin/release/vps-setup.exe"
