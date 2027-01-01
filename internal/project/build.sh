# Runs as root in a new Debian container after machine.sh and node.sh, and makes it the machine that builds of websites and of
# functions start from. The checksum of Corepack is from the file in the npm registry.
corepack=0.37.0
corepack_sum=6d6d915f2ff791d251248003ba839842735be525adec278f7058755c51f5ef60

# Some packages of npm and for Python compile a part of themselves.
$apt install -y --no-install-recommends git make g++ python3-pip python3-dev >/dev/null
$apt clean

# Corepack gets the version of pnpm or Yarn that a project asks for.
download "https://registry.npmjs.org/corepack/-/corepack-$corepack.tgz" corepack.tgz $corepack_sum
npm install --global --no-audit --no-fund ./corepack.tgz >/dev/null
corepack enable
cd /
rm -rf "$OLDPWD"

useradd --uid 1000 --user-group --home-dir /build --shell /bin/sh builder
install -d -o builder -g builder /build /build/code
echo "The machine for builds is ready"
