#!/bin/bash
# Turns this computer into a VPS, and tries what an owner does with it: install, install again, Agent Pool on and off,
# update, a broken update, an exchanged one, an older one, one that is cut off, giving back memory and disk, new projects,
# the build of a website, apps in a project, and functions.
#
#   deploy/test-vps.sh make FOLDER   builds the versions for that. Needs web/dist and node_modules, and changes nothing else
#   deploy/test-vps.sh try FOLDER    installs them. Only for a computer that is thrown away afterwards, with Ubuntu 26.04
#
# The versions trust a key that is made for them, and get their updates from this computer. The real key and the real
# releases have no part in it.
set -euo pipefail
export LC_ALL=C
command=${1:-} work=${2:-}
[ $# = 2 ] && [[ $command =~ ^(make|try)$ ]] || { echo "Usage: deploy/test-vps.sh make|try FOLDER" >&2; exit 2; }
port=8099
say() { printf '\n=== %s\n' "$*"; }
fail() { echo "FAILED: $*" >&2; exit 1; }

if [ "$command" = make ]; then
  mkdir -p "$work"
  work=$(cd "$work" && pwd)
  releases=$work/releases
  arch=$(go env GOARCH)
  file=vps-linux-$arch.tar.gz
  cd "$(dirname "$0")/.."
  mkdir "$work/code" "$releases"
  parts=(cmd deploy internal npm web go.mod go.sum package.json THIRD_PARTY_NOTICES.md)
  [ ! -d agent-pool ] || parts+=(agent-pool)
  cp -R "${parts[@]}" "$work/code/"
  mkdir -p "$work/code/node_modules/@fontsource"
  cp -R node_modules/@fontsource/questrial "$work/code/node_modules/@fontsource/"
  cd "$work/code"
  go run ./cmd/vps-release -key "$work/key" key >/dev/null
  sed -i "s|^var base = .*|var base = \"http://127.0.0.1:$port\"|" internal/release/fetch.go
  grep -q "127.0.0.1:$port" internal/release/fetch.go

  for version in 0.0.1 0.0.2 0.0.3 0.0.4 0.0.5; do
    out=$releases/download/v$version
    deploy/build.sh $version "$out" "$file"
    if [ $version = 0.0.3 ]; then
      say "$version has a dashboard that ends at once"
      mkdir "$work/broken"
      tar -xzf "$out/$file" -C "$work/broken"
      printf '#!/bin/sh\nexit 1\n' >"$work/broken/vps-control"
      (cd "$work/broken" && tar -czf "$out/$file" -- *)
    fi
    echo "Version $version" >"$work/notes"
    go run ./cmd/vps-release -key "$work/key" sign $version "$work/notes" "$out"
    if [ $version = 0.0.4 ]; then
      say "$version is exchanged after it was signed"
      printf x | dd of="$out/$file" bs=1 seek=100 conv=notrunc status=none
    fi
  done
  go test -c -o "$work/apps.test" ./internal/apps
  go test -c -o "$work/project.test" ./internal/project
  go test -c -o "$work/functions.test" ./internal/functions
  mkdir "$work/first"
  tar -xzf "$releases/download/v0.0.1/$file" -C "$work/first"
  exit
fi

[ "${CI:-}" = true ] || fail "This changes the whole system. It is only for a computer that is thrown away (then set CI=true)"
work=$(cd "$work" && pwd)
releases=$work/releases
user=$(id -un)

status() { jq -r ".$1 // \"\"" /var/lib/vps-control-update/status.json; }
is() { [ "$2" = "$3" ] || fail "$1 is \"$2\", and should be \"$3\""; }
# within SECONDS COMMAND...: until the command succeeds
within() {
  local left=$1
  shift
  until "$@" >/dev/null 2>&1; do
    [ "$((left -= 1))" -gt 0 ] || fail "This did not happen in time: $*"
    sleep 1
  done
}
answers() { [ "$(sudo curl -sf -m 5 --unix-socket /run/vps-control/health.sock http://x/health | jq -r .version)" = "$1" ]; }
runs() { within 90 answers "$1"; }
# offer VERSION: what "latest" is at GitHub
offer() { rm -rf "$releases/latest"; mkdir "$releases/latest"; ln -s "../download/v$1" "$releases/latest/download"; }
# update VERSION: as the dashboard starts it. The unit fails when the update does not end well.
update() { sudo systemctl start "vps-control-update@$1.service" || true; }
# after VERSION STAGE NOW: how the update to VERSION ended, and what runs now
after() {
  is "The version of the update" "$(status version)" "$1"
  is "The end of the update ($(status error))" "$(status stage)" "$2"
  runs "$3"
  sudo test ! -e /var/lib/vps-control-update/previous || fail "The update left /var/lib/vps-control-update/previous behind"
}

say "ZFS, which the kernel of this computer may come without"
export DEBIAN_FRONTEND=noninteractive
sudo apt-get update -qq
sudo modprobe zfs || {
  sudo -E apt-get install -y -qq "linux-main-modules-zfs-$(uname -r)" >/dev/null ||
    sudo -E apt-get install -y -qq "linux-headers-$(uname -r)" zfs-dkms >/dev/null
  sudo modprobe zfs
}
cat /sys/module/zfs/version

(cd "$releases" && exec python3 -m http.server --bind 127.0.0.1 $port) >"$work/http.log" 2>&1 &
server=$!
trap 'kill $server' EXIT

say "Install"
# As a cloud image comes, without swap.
sudo swapoff -a
sudo sed -i -E '/^[^#]+[[:space:]]swap[[:space:]]/d' /etc/fstab
touch "$work/before"
sudo install -d -m 700 -o "$user" /var/lib/vps-control
printf 'password-for-ci\npassword-for-ci\n127.0.0.1\n' | "$work/first/vps-control" setup
sudo sh "$work/first/install.sh" "$user"
runs 0.0.1
sudo incus storage show projects >/dev/null

say "Swap, and what goes last when the memory runs out"
if sudo test -e /var/lib/vps-control-swap/file; then
  is "The swap" "$(swapon --show=NAME --noheadings)" /var/lib/vps-control-swap/file
else
  [ "$(df --output=avail -BG /var/lib | tail -1 | tr -dc 0-9)" -lt 24 ] || fail "There is room for a swap file, and there is none"
  echo "This computer has too little space for a swap file"
fi
is "The protection of the dashboard" "$(sudo cat "/proc/$(systemctl show -P MainPID vps-control)/oom_score_adj")" -900
is "The protection of the web server" "$(sudo cat "/proc/$(systemctl show -P MainPID vps-control-sites)/oom_score_adj")" -900

say "Incus cannot take all of the memory"
[ "$(cat /sys/fs/cgroup/system.slice/incus.service/memory.max)" != max ] || fail "Incus has no limit"
is "What Incus does when one of its programs took too much" "$(systemctl show -P OOMPolicy incus)" continue

say "Install again"
sudo sh "$work/first/install.sh" "$user"
sleep 5
runs 0.0.1
for unit in $(cd "$work/first" && find . -name 'vps-control*.service' ! -name '*@*' -printf '%f\n'); do
  ! systemctl is-failed --quiet "$unit" || fail "$unit has failed"
done

say "The services that others can reach make no links"
# The dashboard opens their sockets, and a link in the place of one could lead it to the socket of Docker. Each unit runs
# here under another name, with a small program that tries it. links UNIT LINES: without the lines that start like this.
links() {
  {
    grep -vE "^(Exec|Condition|LoadCredential|Restart|RuntimeDirectory|WantedBy|$2)" "/etc/systemd/system/$1.service"
    printf '%s\n' '[Service]' Type=oneshot RuntimeDirectory=vps-control-trial \
      "ExecStart=/bin/sh -ec 'cd /run/vps-control-trial; touch file; if ln -s /run/docker.sock link; then exit 9; fi'"
  } | sudo tee /run/systemd/system/vps-control-trial.service >/dev/null
  sudo systemctl daemon-reload
  sudo systemctl start vps-control-trial 2>/dev/null || true
  systemctl show --value -p ExecMainStatus vps-control-trial
}
services=(vps-control-sites vps-control-storage)
[ ! -e "$work/first/agent-pool.tar" ] || services+=(vps-control-pool)
for unit in "${services[@]}"; do
  is "What came of a link by $unit" "$(links "$unit" nothing)" 0
  is "What came of a link by $unit without its filter" "$(links "$unit" SystemCall)" 9 # or this shows nothing
done
sudo rm /run/systemd/system/vps-control-trial.service
sudo systemctl daemon-reload

say "Only cloudflared gets to the doors of the dashboard"
# Whoever reaches these sockets can say from which address a visitor comes.
doors=/run/vps-control-door
is "The rights of the folder" "$(stat -c '%a %U %G' $doors)" "2710 $user vps-control-door"
is "Who has the group" "$(getent group vps-control-door | cut -d: -f4)" ""
is "The groups of cloudflared" "$(systemctl show --value -p User -p SupplementaryGroups vps-control-web | sort | xargs)" "vps-control-door vps-control-web"
# asks SOCKET, then options of systemd-run: the status that a program with these users and groups gets
asks() {
  local socket=$1
  shift
  sudo systemd-run --quiet --pipe --wait --collect "$@" \
    /usr/bin/curl -s -m 5 -o /dev/null -w '%{http_code}' --unix-socket "$doors/$socket.sock" -H "CF-Connecting-IP: 203.0.113.7" http://localhost/ || true
}
for door in owner dev; do
  is "The rights of $door.sock" "$(sudo stat -c '%a %U %G' $doors/$door.sock)" "660 $user vps-control-door"
  is "What cloudflared gets from $door.sock" "$(asks $door -p User=vps-control-web -p SupplementaryGroups=vps-control-door)" 403 # there is no main domain
  for other in "-p User=nobody" "-p User=vps-control-web" "-p User=vps-control-sites -p Group=vps-control-web" "-p User=vps-control-storage" "-p User=vps-control-pool"; do
    [ "$other" != "-p User=vps-control-pool" ] || getent passwd vps-control-pool >/dev/null || continue
    # shellcheck disable=SC2086
    is "What a program with $other gets from $door.sock" "$(asks $door $other)" 000
  done
done

say "Every file that install.sh makes can be put back"
# These are systemFiles in internal/update/apply.go.
back='^(/etc/systemd/system/(vps-control[^/]*|incus\.service\.d/vps-control\.conf)|/usr/local/bin/vps-control|/usr/local/lib/vps-control/[^/]+|/etc/sudoers\.d/vps-control|/etc/modprobe\.d/vps-control\.conf|/etc/ssh/sshd_config\.d/vps-control\.conf)$'
# These come from the packages of Ubuntu while they are installed, from useradd, and from the first use of incus. /opt/hca is the program of GitHub that runs these jobs.
ubuntu='^(/opt/hca/.*|/etc/(passwd|shadow|group|gshadow|subuid|subgid)-?|/etc/(hostid|ld\.so\.cache|zfs/zpool\.cache)|/etc/apparmor\.d/local/.*|/root/\.config/incus/.*|/usr/(lib|src)/.*(\.cache|\.pyc|/modules/.*|/zfs-.*)|/usr/share/.*(\.cache|\.compiled|\.pyc))$'
sudo find /etc /opt /root /usr -xdev -type f -newer "$work/before" | sort >"$work/changed"
sudo cat /var/lib/dpkg/info/*.list | sort >"$work/packages"
grep -q '^/etc/systemd/system/vps-control.service$' "$work/changed" # or this looks at the wrong files
if comm -23 "$work/changed" "$work/packages" | grep -vE "$back" | grep -vE "$ubuntu"; then
  fail "An update could not put these files back. See systemFiles in internal/update/apply.go"
fi

if [ -e "$work/first/agent-pool.tar" ]; then
  page() { sudo curl -s -m 5 -o /dev/null --unix-socket /run/vps-control-pool/page.sock http://localhost/; }
  say "Agent Pool runs when it is on, and only then"
  sudo systemctl start vps-control-pool
  ! systemctl is-active --quiet vps-control-pool || fail "Agent Pool runs although it is off"
  touch /var/lib/vps-control/pool.on
  sudo systemctl start vps-control-pool
  within 30 page
  curl -s -m 5 -o /dev/null --unix-socket /run/vps-control-pool/share.sock http://localhost/ || fail "Not everybody can ask at share.sock"
  ! sudo -u nobody curl -s -m 5 -o /dev/null --unix-socket /run/vps-control-pool/page.sock http://localhost/ || fail "Everybody can open page.sock"
fi

say "What starts by itself, to give back what projects do not use"
for timer in reclaim trim; do systemctl is-active --quiet vps-control-$timer.timer || fail "Nothing starts vps-control-$timer"; done
sudo systemctl start vps-control-reclaim.service

say "Update"
before=$(sudo sha256sum /var/lib/vps-control/tunnel.json)
# Visitors only notice the update of a part that is another one than before, and here just the dashboard is.
others() { systemctl show -p Id -p InvocationID "${services[@]}" vps-control-firewall vps-control-address vps-control-images.socket incus ssh; }
ran=$(others)
offer 0.0.2
update 0.0.2
after 0.0.2 "done" 0.0.2
is "What ran before the update" "$(others)" "$ran"
is "The key of the VPS" "$(sudo sha256sum /var/lib/vps-control/tunnel.json)" "$before"

say "A version that does not work goes back"
offer 0.0.3
update 0.0.3
after 0.0.3 undone 0.0.2
is "The key of the VPS" "$(sudo sha256sum /var/lib/vps-control/tunnel.json)" "$before"

say "A file that was exchanged is refused"
offer 0.0.4
update 0.0.4
after 0.0.4 refused 0.0.2

say "An older version is refused"
offer 0.0.1
update 0.0.1
after 0.0.1 refused 0.0.2

say "An update that is cut off goes back"
offer 0.0.5
sudo systemctl start --no-block vps-control-update@0.0.5.service
checking() { [ "$(status version) $(status stage)" = "0.0.5 checking" ]; }
within 300 checking
sudo systemctl kill -s KILL vps-control-update@0.0.5.service
undone() { [ "$(status stage)" = undone ]; }
within 300 undone
within 60 sudo test ! -e /var/lib/vps-control-update/previous
after 0.0.5 undone 0.0.2

if [ -e "$work/first/agent-pool.tar" ]; then
  say "Agent Pool still runs after all of this, and ends when it is off"
  within 30 page
  rm /var/lib/vps-control/pool.on
  sudo systemctl stop vps-control-pool
  sudo systemctl start vps-control-pool
  ! systemctl is-active --quiet vps-control-pool || fail "Agent Pool runs although it is off"
fi
say "Memory of files goes back from a project that does nothing"
sudo env HOME=/root RECLAIM_FOR_REAL=1 "$work/project.test" -test.run '^TestRealReclaim$' -test.v -test.timeout 15m

say "New projects have Docker, and share the images of the VPS"
sudo env HOME=/root READY_FOR_REAL="debian/13 ubuntu/26.04" IMAGES_STOP="systemctl stop vps-control-images.socket vps-control-images.service" \
  "$work/project.test" -test.run '^(TestRealReady|TestRealImages)$' -test.v -test.timeout 40m
sudo systemctl start vps-control-images.socket
# The socket opens its port, and has to do so again after the address, which closes all of them.
sudo systemctl restart vps-control-address
open_port() { sudo iptables -S INPUT | awk '/192\.0\.2\.1/ && !n++ && /--dport 5000 -j ACCEPT/ { ok = 1 } END { exit !ok }'; }
within 10 open_port
# The program for the images, with its own user and all its walls, must not reach the VPS or a private network.
wall() {
  { grep -vE '^(Requires|ExecStart|CacheDirectory)' /etc/systemd/system/vps-control-images.service; printf '%s\n' Type=oneshot "ExecStart=/usr/bin/curl -s -m 5 -o /dev/null $1"; } |
    sudo tee /run/systemd/system/vps-control-trial.service >/dev/null
  sudo systemctl daemon-reload
  sudo systemctl start vps-control-trial 2>/dev/null || true
  systemctl show --value -p ExecMainStatus vps-control-trial
}
is "The way to the internet" "$(wall https://registry-1.docker.io/v2/)" 0
[ "$(wall "http://127.0.0.1:$port/")" != 0 ] || fail "The program for the images reaches the localhost of the VPS"
sudo rm /run/systemd/system/vps-control-trial.service
sudo systemctl daemon-reload

say "Functions, each with the time of its first call"
sudo env HOME=/root FUNCTIONS_FOR_REAL=incus "$work/functions.test" -test.run '^TestReal$' -test.v -test.timeout 40m

say "What projects do not use goes back"
# Something that was deleted has to make the file of the projects smaller. The images of new projects, which came in the
# background until now, make it larger meanwhile, so this looks at what the file has and the projects do not use.
image=/var/lib/incus/disks/projects.img
unused() {
  sudo zpool sync projects
  sudo sync "$image"
  local file used
  file=$(sudo du -B1 "$image" | cut -f1)
  used=$(sudo zpool get -Hpo value allocated projects)
  echo "The file has $((file >> 20)) MB, and the projects use $((used >> 20)) MB of it" >&2
  echo $(((file - used) >> 20))
}
sudo zfs create -o mountpoint=/mnt/vps-trial -o compression=off projects/trial
sudo dd if=/dev/urandom of=/mnt/vps-trial/file bs=1M count=1024 status=none
unused >/dev/null
sudo zfs destroy projects/trial
freed() { sudo zpool sync projects; [ "$(sudo zpool get -Hpo value freeing projects)" = 0 ]; }
within 60 freed
unused >/dev/null # ZFS can have given back a part of it by itself already
sudo systemctl start vps-control-trim.service
is "The end of the trim" "$(systemctl show --value -p Result vps-control-trim.service)" success
left=$(unused)
sudo zpool status -t projects
late=
if [ "$left" -gt 300 ]; then
  late="The file of the projects did not get smaller" # said at the end: the rest works without it
  # Whether ZFS needed more time, or does not give this back at all.
  sudo zpool sync projects
  sudo zpool trim -w projects
  unused
fi

say "The build of a website, in a machine that is made for it"
sudo env HOME=/root BUILD_FOR_REAL=1 "$work/project.test" -test.run '^TestRealBuild$' -test.v -test.timeout 40m

# Each system for projects on one kind of computer.
system=ubuntu/26.04
# GitHub has MySQL on its computers, whose AppArmor profile goes by the path of the program. It also counts in projects, and
# keeps the MySQL there from starting. The Ubuntu of a VPS does not have that profile.
for profile in /etc/apparmor.d/*mysqld*; do [ ! -e "$profile" ] || sudo apparmor_parser -R "$profile" || true; done
[ "$(uname -m)" = x86_64 ] || system=debian/13
say "An app from a repository, and databases, in a project with $system"
sudo env HOME=/root APPS_PROJECT=$system APPS_DATABASES="postgres mysql redis" "$work/apps.test" -test.run '^TestReal$' -test.v -test.timeout 25m

say "Apps without a Dockerfile, in the machine for builds"
sudo env HOME=/root APPS_PROJECT=$system APPS_RAILPACK="node react next python php java dotnet" "$work/apps.test" -test.run '^TestRealRailpack$' -test.v -test.timeout 40m

[ -z "$late" ] || fail "$late"
say "All of it works"
