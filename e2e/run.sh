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
CGO_ENABLED=0 GOOS=linux go build -o "$out/bin/" ./cmd/vps-control ./cmd/vps-connect ./e2e/cloudflare
docker build --quiet --tag vps-e2e "$src/e2e"

# The rights are for the other computers in the tests: each gets a network of its own inside this container.
docker run --rm --init --name "vps-e2e-$$" --network none --memory 700m --env CI --env OWNER="$(id -u):$(id -g)" \
  --cap-add SYS_ADMIN --cap-add NET_ADMIN \
  --volume "$src/e2e:/work/e2e:ro" --volume "$out:/out" \
  vps-e2e bash -c 'trap "chown -R $OWNER /out" EXIT; npx tsc -p e2e && npx playwright test -c e2e "$@"' - "$@"
