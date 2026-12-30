#!/bin/bash
# Tests the real programs with a real browser, in one container without a network.
# Usage: e2e/run.sh [options of "playwright test", such as -g "sign in"]
# Needs Go, Node.js and Docker. Screenshots and traces go to $E2E_OUT, or to e2e/out.
set -euo pipefail
cd "$(dirname "$0")/.."
out=${E2E_OUT:-$PWD/e2e/out}
rm -rf "$out/shots" "$out/results"
mkdir -p "$out/bin" "$out/shots" "$out/results"
# Git Bash on Windows: Docker wants a path like C:/x, and what is meant for the container has to stay as it is.
if command -v cygpath >/dev/null; then
  out=$(cygpath -m "$out") src=$(cygpath -m "$PWD")
  export MSYS_NO_PATHCONV=1
fi
src=${src:-$PWD}

[ -d node_modules ] || npm ci --no-audit --no-fund
npm run build
export CGO_ENABLED=0 GOOS=linux
# The programs on the host computer are one version behind those on the VPS.
of() { echo "-X vps-control/internal/release.Version=$1"; }
go build -o "$out/bin/" ./cmd/vps-connect ./cmd/vps-sites ./e2e/cloudflare
go build -ldflags "$(of 1.2.0)" -o "$out/bin/" ./cmd/vps-control
go build -ldflags "$(of 1.1.0)" -o "$out/bin/" ./e2e/host
rm -rf "$out/units" "$out/pool"
mkdir "$out/units"
cp deploy/*.service "$out/units/"
if [ -d agent-pool ]; then # it can be left out, and then its tests are too
  agent-pool/stage.sh "$out/pool"
  (cd "$out/pool" && tar -cf ../units/agent-pool.tar -- *)
fi
docker build --quiet --tag vps-e2e "$src/e2e"

# The rights are for the other computers in the tests: each gets a network of its own inside this container.
docker run --rm --init --name "vps-e2e-$$" --network none --memory 700m --env CI --env OWNER="$(id -u):$(id -g)" \
  --cap-add SYS_ADMIN --cap-add NET_ADMIN \
  --volume "$src/e2e:/work/e2e:ro" --volume "$out:/out" \
  vps-e2e bash -c 'trap "chown -R $OWNER /out" EXIT; npx tsc -p e2e && npx playwright test -c e2e "$@"' - "$@"
