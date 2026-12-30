#!/bin/sh
# Builds the files of a release: deploy/build.sh [VERSION FOLDER [FILE...]]
# It needs web/dist from "npm run build", and node_modules for the font of Agent Pool. The same source and Go always give
# the same files. The workflow "Release" runs it, signs the files and publishes them.
# Without a version it does everything for your own use, into bin/release. Those files are not signed. The next release
# counts as newer than they are, so a VPS made with them gets it like any other. With FILEs it only makes these.
set -eu
export LC_ALL=C CGO_ENABLED=0
if [ $# -ge 2 ]; then
  version=$1
  mkdir -p "$2"
  out=$(cd "$2" && pwd)
  cd "$(dirname "$0")/.."
  shift 2
elif [ $# = 0 ]; then
  cd "$(dirname "$0")/.."
  npm ci --ignore-scripts --silent
  npm run build
  version=$(deploy/version.sh)
  mkdir -p bin/release
  out=$PWD/bin/release
else
  echo "Usage: deploy/build.sh [VERSION FOLDER [FILE...]]" >&2
  exit 2
fi
only=$*
# On a Mac it is not the usual one, and has another name.
tar=$(command -v gtar || echo tar)
"$tar" --version 2>/dev/null | grep -q GNU || { echo "This needs GNU tar. On a Mac: brew install gnu-tar" >&2; exit 1; }
[ -f web/dist/index.html ] || { echo "There is no web/dist. Run: npm ci --ignore-scripts && npm run build" >&2; exit 1; }
payload=cmd/vps-setup/payload
work=$(mktemp -d)
clean() { find $payload -type f ! -name README -delete; }
trap 'clean; rm -rf "$work"' EXIT

wanted() {
  case " ${only:-$1} " in *" $1 "*) ;; *) return 1 ;; esac
}
# build PROGRAM OS ARCH FILE
build() {
  # An update only restarts the server for sites when its file is another one, so that one gets no version.
  set -- "$@" "-X vps-control/internal/release.Version=$version"
  [ "$1" != vps-sites ] || set -- "$1" "$2" "$3" "$4" ""
  GOOS=$2 GOARCH=$3 go build -trimpath -buildvcs=false -ldflags="-s -w $5" -o "$4" "./cmd/$1"
  # The licences of others want to be told with the program. One that is missing here is a new library.
  for module in $(go version -m "$4" | awk '$1 == "dep" { print $2 }'); do
    grep -qxF "## $module" THIRD_PARTY_NOTICES.md || { echo "$module is not in THIRD_PARTY_NOTICES.md" >&2; exit 1; }
  done
}
# pack FILE FOLDER: nothing about this computer or the time gets into it. Windows has no modes, so all are the same.
pack() {
  (cd "$2" && "$tar" --sort=name --mtime=@0 --owner=0 --group=0 --numeric-owner --mode=755 -cf - -- *) >"$1"
}
# files_of_vps ARCH: everything that a VPS gets, in $work/ARCH
files_of_vps() {
  [ ! -d "$work/$1" ] || return 0
  mkdir "$work/$1"
  build vps-control linux "$1" "$work/$1/vps-control"
  build vps-sites linux "$1" "$work/$1/vps-sites"
  cp deploy/install.sh deploy/*.service "$work/$1/"
  [ ! -f "$work/agent-pool.tar" ] || cp "$work/agent-pool.tar" "$work/$1/"
}

if [ -d agent-pool ]; then
  agent-pool/stage.sh "$work/agent-pool"
  pack "$work/agent-pool.tar" "$work/agent-pool"
else
  echo "There is no folder agent-pool, so this version comes without Agent Pool."
fi

for arch in amd64 arm64; do
  file=vps-linux-$arch.tar.gz
  wanted "$file" || continue
  files_of_vps "$arch"
  pack "$work/packed" "$work/$arch"
  gzip -9n <"$work/packed" >"$out/$file"
done

for system in windows/amd64 windows/arm64 linux/amd64 linux/arm64 darwin/amd64 darwin/arm64; do
  os=${system%/*} arch=${system#*/} end=
  [ "$os" != windows ] || end=.exe
  file=vps-connect-$os-$arch$end
  ! wanted "$file" || build vps-connect "$os" "$arch" "$out/$file"
  file=vps-setup-$os-$arch$end
  [ $system != windows/arm64 ] || continue # nobody could try Hyper-V there
  wanted "$file" || continue
  # The installer has the VPS and the programs for this computer in it.
  files_of_vps "$arch"
  clean
  cp "$work/$arch"/* $payload/
  build vps-agent "$os" "$arch" $payload/vps-agent$end
  [ "$os" != windows ] || build vps "$os" "$arch" $payload/vps.exe # what somebody types there. On Linux a link does it
  build vps-connect "$os" "$arch" $payload/vps-connect$end
  build vps-setup "$os" "$arch" "$out/$file"
done

! wanted THIRD_PARTY_NOTICES.md || cp THIRD_PARTY_NOTICES.md "$out/"
for file in $only; do
  [ -f "$out/$file" ] || { echo "There is no $file in a release" >&2; exit 1; }
done
echo "Version $version is in $out"
