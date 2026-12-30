#!/bin/bash
# Makes a real VPS on this computer with vps-setup, uses it, breaks it, and removes it again, as an owner would.
#
#   deploy/test-host.sh try FOLDER       FOLDER has vps-setup and vps-connect from deploy/build.sh, for this computer
#   deploy/test-host.sh whole FOLDER     the same without a virtual machine: this computer becomes the VPS. It needs no KVM
#   deploy/test-host.sh refused FOLDER   for a computer that cannot run one: vps-setup has to say no, and to leave nothing
#   deploy/test-host.sh logs             after a failure: what the services and the VPS say
#
# Only for a computer that is thrown away afterwards, with Ubuntu 26.04 or macOS. Without virtualization "try" fails: a job that
# tests nothing must not look like one that passed. This has to work with bash 3.2, the one of macOS.
#
# What sudo says goes into files of this user, and is meant to:
# shellcheck disable=SC2024
set -euo pipefail
export LC_ALL=C
command=${1:-}
case $command:$# in
  try:2 | whole:2 | refused:2 | logs:1) ;;
  *) echo "Usage: deploy/test-host.sh try|whole|refused FOLDER, or deploy/test-host.sh logs" >&2; exit 2 ;;
esac
say() { printf '\n=== %s\n' "$*"; }
fail() {
  echo "FAILED: $*" >&2
  tail -n 30 "${work:-}/connect.log" 2>/dev/null >&2 || true
  exit 1
}
[ "${CI:-}" = true ] || fail "This changes the whole system. It is only for a computer that is thrown away (then set CI=true)"

isMac=false
[ "$(uname -s)" != Darwin ] || isMac=true
port=51820
if $isMac; then
  ours="/Library/Application Support/VPS Control"
  data=$ours/machines run=/var/run/vps-control/vps
  firewall=/usr/libexec/ApplicationFirewall/socketfilterfw
  limited() { sudo perl -e 'alarm shift; exec @ARGV' "$@"; }
  hasVirtualization() { [ "$(sysctl -n kern.hv_support)" = 1 ]; }
else
  data=/var/lib/vps-host run=/run/vps-host/vps
  limited() { sudo timeout "$@"; }
  hasVirtualization() { [ -c /dev/kvm ] && sudo sh -c ': <>/dev/kvm'; } # without the first part, it would make a file
fi
if [ "$command" = logs ]; then
  if $isMac; then
    for service in agent machine.vps machine.web machine.shop update recover; do sudo launchctl print "system/vps-control.$service" || true; done
    sudo sh -c 'tail -n 200 "$1"/logs/*' sh "$ours" || true
    tail -n 50 "$HOME/Library/Application Support/VPS Control/vps-connect.log" || true
    sudo ls -lR "$ours" "$run" || true
  else
    systemctl status 'vps-*' --no-pager || true
    sudo journalctl -u 'vps-*' --no-pager | tail -n 300
    sudo ls -lR /etc/vps-host /var/lib/vps-host /var/lib/vps-host-agent "$run" || true
  fi
  say "The console of the VPS"
  limited 5 python3 -c 'import socket, sys
s = socket.socket(socket.AF_UNIX)
s.connect(sys.argv[1])
s.sendall(b"all\n")
while text := s.recv(65536): sys.stdout.buffer.write(text); sys.stdout.flush()' "$run/console.sock" | tail -n 200 || true
  exit
fi

work=$(mktemp -d)
case $(uname -m) in x86_64) arch=amd64 ;; *) arch=arm64 ;; esac
for program in vps-setup vps-connect; do install -m 755 "$2/$program-$($isMac && echo darwin || echo linux)-$arch" "$work/$program"; done
log=$work/setup.log
mkdir "$work/spare"
password='password-for-ci'

is() { [ "$2" = "$3" ] || fail "$1 is \"$2\", and should be \"$3\""; }
# within SECONDS COMMAND...: until the command succeeds
within() {
  local end=$((SECONDS + $1))
  shift
  until "$@" >/dev/null 2>&1; do
    [ $SECONDS -lt $end ] || fail "This did not happen in time: $*"
    sleep 1
  done
}
# setup CODE ARGUMENTS...: vps-setup has to end with this code. Whoever types the answers is on stdin.
setup() {
  local want=$1 code=0
  shift
  # A computer of GitHub has 4 threads and little disk, so the VPS gets less than usual.
  sudo VPS_TEST_SMALL=1 "$work/vps-setup" "$@" >"$log" 2>&1 || code=$?
  cat "$log"
  is "The end of vps-setup $*" "$code" "$want"
}
# hears TEXT: whether vps-setup has said this, in however many lines
hears() { tr -s '[:space:]' ' ' <"$log" | grep -F "$1" >/dev/null || fail "Nobody hears this: $1"; }
# whole_answers: the whole PC, the password twice, Enter for the page with the key, a folder on another drive, and Enter to install
whole_answers() { printf '2\n%s\n%s\n\nAnother folder\n%s\n\n' "$password" "$password" "$work/stick"; }
# type_answers: a virtual machine, the usual name, the password twice, a folder of its own for the spare key, and Enter to install
type_answers() { printf '1\n\n%s\n%s\nAnother folder\n%s\n\n' "$password" "$password" "$work/spare"; }
# type_more is for a VPS after the first one: how this computer runs them and the name are known.
type_more() { type_answers | tail -n +3; }
# with_password ARGUMENTS...: setup 0, for a command that asks for the password of the dashboard
with_password() { echo "$password" | setup 0 "$@"; }

# computer lists what an installation could leave. Only names, owners and rights: a time or a cache may change.
computer() { if $isMac; then mac; else linux; fi; }
mac() {
  # macOS does work of its own all the time, so elsewhere only our names count. It keeps some folders even from root.
  sudo find /Library/LaunchDaemons /Library/LaunchAgents "/Library/Application Support" "$HOME/Library/LaunchAgents" -maxdepth 1 \
    -exec stat -f 'file %N %Sp %Su:%Sg' {} + || true
  sudo find /Library /usr/local /private/etc /private/tmp /private/var "$HOME" -xdev \
    \( -path "$HOME/work" -o -path "$HOME/actions-runner" -o -path "/private$work" -o -path /private/var/db -o -name DiagnosticReports \) -prune \
    -o \( -iname '*vps*' -o -name '*vfkit*' \) -print 2>/dev/null | sed 's/^/file /' || true
  sudo find /private/var/db -maxdepth 1 -name '*vps*' | sed 's/^/file /' # the lock of vps-setup
  dscl . -list /Users | sed 's/^/user /'
  dscl . -list /Groups | sed 's/^/group /'
  for domain in system "gui/$(id -u)"; do
    sudo launchctl print "$domain" 2>/dev/null | grep -o 'vps-control[a-z0-9.-]*' | sort -u | sed "s|^|loaded $domain |" || true
  done
  pgrep -l '^(vps-|vfkit|caffeinate)' | sed 's/^[0-9]*/process/' || true
  sudo "$firewall" --listapps | grep -i vps | sed -E 's/^ *[0-9]+ *: */firewall /' || true
}
linux() {
  sudo find /etc /home /opt /root /srv /usr /var/lib /var/spool -xdev \
    \( -path /home/runner/work -o -path /home/runner/actions-runner -o -path '/home/runner/*/_diag' -o -path /var/lib/apt -o -path /var/lib/docker -o -path /var/lib/containerd \) -prune \
    -o -printf 'file %p %y %m %U:%G\n'
  # systemd gives the folders of a service another end at each start.
  sudo find /run /tmp /var/tmp /var/log /var/cache -xdev -name '*vps*' ! -path "$work*" -printf 'file %p\n' | sed -E 's|(/systemd-private-[^/]*\.service)-[A-Za-z0-9]{6}|\1|'
  getent passwd | sed 's/^/user /'
  getent group | sed 's/^/group /'
  dpkg-query -W -f 'package ${Package}:${Architecture} ${db:Status-Status}\n' # no version: QEMU can need a newer library, which then stays
  systemctl list-unit-files --no-legend --plain | awk '$2 != "transient" { print "unit", $1, $2 }' # those come and go. Ours are in the next list
  systemctl list-units --all --no-legend --plain 'vps*' | awk '{ print "loaded", $1, $3 }'
  pgrep -l '^(vps-|qemu)' | sed 's/^[0-9]*/process/' || true
  sudo ufw status | sed 's/^/firewall /'
}
# These come from the work of Ubuntu itself: a package that was there for a moment lets it make its lists again.
ubuntu='^. file (/etc/(ld\.so\.cache|mailcap)|/usr/(lib|share)/.*(\.cache|\.pyc|__pycache__)|/var/lib/(dpkg|systemd|update-notifier|PackageKit|fwupd|logrotate|private|cloud|waagent|snapd)/[^ ]*) '
# same [BEFORE]: nothing is different from that list, which is the one from before everything when it is not given
same() {
  computer | sort >"$work/after"
  # Not in one line with grep: diff has the exit code 1 when it finds something, and with pipefail that would look like nothing.
  diff "${1:-$work/before}" "$work/after" >"$work/changes" || [ $? = 1 ] || fail "Could not compare"
  if grep '^[<>]' "$work/changes" | grep -vE "$ubuntu"; then
    fail "This is not as it was before (< is gone, > is new)"
  fi
}

if [ "$command" = refused ]; then
  ! hasVirtualization 2>/dev/null || fail "This computer can run virtual machines, so it can do more than this: deploy/test-host.sh try"
  computer | sort >"$work/before"
  type_answers | setup 1 add
  grep -qi virtuali "$log" || fail "It does not say that the virtualisation is missing"
  setup 0 uninstall --check </dev/null
  same
  say "It says no, and leaves nothing"
  exit
fi

[ "$command" = whole ] || hasVirtualization || fail "This computer has no virtualization, so nothing of a VPS can be tested here"

# --- What asks the VPS

if $isMac; then
  own=$(ipconfig getifaddr "$(route -n get 1.1.1.1 | awk '/interface:/ { print $2 }')")
else
  own=$(ip -4 route get 1.1.1.1 | sed -n 's/.* src \([0-9.]*\).*/\1/p')
fi
page=http://localhost:8787
answers_page() { curl -sf -m 5 -o /dev/null "$page/"; }
sign_in() {
  curl -sf -m 20 -c "$work/cookies" -H 'Content-Type: application/json' -d "{\"password\":\"$password\"}" "$page/api/login" >"$work/session" || return
  jq -er .key "$work/session" >"$work/session-key"
}
# api METHOD PATH [BODY]: the answer of the dashboard, and an error when it refuses
api() {
  curl -sS --fail-with-body -m 300 -b "$work/cookies" -H "X-Vps-Key: $(cat "$work/session-key")" -H 'Content-Type: application/json' -X "$1" ${3:+-d "$3"} "$page$2"
}
# host FILTER: what the dashboard knows of this computer
host() { api GET /api/host | jq -e "$1"; }
isBack() { answers_page && sign_in && host '.connected and .status != null'; }

# inside COMMAND: runs it as root in the VPS, on the console that also vps-setup console opens. That works without the network.
cat >"$work/console.py" <<'P'
import re, socket, sys, time
path, password, command = sys.argv[1:]
console = socket.socket(socket.AF_UNIX)
console.connect(path)
console.sendall(b'quiet\n')
text = ''
def read(until, seconds):
    global text
    end = time.time() + seconds
    while not (found := re.search(until, text, re.S)):
        console.settimeout(max(0.01, end - time.time()))
        try:
            part = console.recv(65536)
        except socket.timeout: # its other name, TimeoutError, is newer than the Python of macOS
            return None
        if not part:
            sys.exit('The console has ended: ' + text[-500:])
        text += part.decode(errors='replace')
    text = text[found.end():]
    return found
def send(line):
    console.sendall(line.encode() + b'\r')
def need(until, seconds):
    return read(until, seconds) or sys.exit('The console does not say ' + until + ': ' + text[-500:])
read('$^', 1) # what was there before
for attempt in range(40):
    text = ''
    send('')
    at = read(r'(login:|# ) *$', 3)
    if at and at[1] == 'login:':
        break
    if at: # somebody is still signed in
        send('exit')
else:
    sys.exit('Nobody can sign in on the console: ' + text[-500:])
send('root')
need('Password: *$', 20)
send(password)
need('# $', 60)
# The quotes keep the marks out of what the console shows while this is typed.
send(f'echo @"begin"; ( {command} ) 2>&1; echo @"end" $?')
said = need(r'@begin\r*\n(.*)@end (\d+)', 200)
send('exit')
read('login: *$', 5)
sys.stdout.write(said[1].replace('\r', ''))
sys.exit(int(said[2]))
P
inside() { limited 400 python3 "$work/console.py" "$run/console.sock" "$password" "$1"; }

# --- Something that only this computer reaches: what a container without a published port is

say "A network for this computer alone"
mkdir "$work/web"
echo secret >"$work/web/index.html"
# It asks for the name of the computer first, which can take half a minute on a Mac.
python3 -m http.server --directory "$work/web" 8098 >/dev/null 2>&1 &
server=$!
if $isMac; then
  hidden=10.99.0.1
  sudo ifconfig lo0 alias $hidden 255.255.255.255
  trap 'kill $server; sudo ifconfig lo0 -alias $hidden' EXIT
else
  hidden=10.99.0.2
  sudo ip netns add not-for-vps
  sudo ip link add not-for-vps type veth peer name eth0 netns not-for-vps
  sudo ip addr add 10.99.0.1/24 dev not-for-vps
  sudo ip link set not-for-vps up
  sudo ip -n not-for-vps addr add 10.99.0.2/24 dev eth0
  sudo ip -n not-for-vps link set eth0 up
  sudo ip netns exec not-for-vps python3 -m http.server --directory "$work/web" 8098 >/dev/null 2>&1 &
  trap 'sudo ip netns pids not-for-vps | xargs -r sudo kill; kill $server; sudo ip netns del not-for-vps' EXIT
fi
for address in "$own" "$hidden"; do within 120 curl -sf -m 2 "http://$address:8098/"; done # or the test below shows nothing

say "Before"
# A firewall that is on needs a rule for the VPS, and has to lose it again.
if $isMac; then
  sudo "$firewall" --setglobalstate on
else
  sudo apt-get update -qq
  command -v ufw >/dev/null || sudo apt-get install -y -qq ufw >/dev/null
  sudo ufw --force enable
  sudo systemctl daemon-reload # GitHub adds a swap file to /etc/fstab after the start, and systemd makes its unit when it next reads its files
fi
computer | sort >"$work/before"
setup 0 uninstall --check </dev/null
setup 0 uninstall --check </dev/null
same

# --- The installation, which is killed in every part of it

accounts() { getent passwd; getent group; }
# whileRuns SECONDS COMMAND...: until the command succeeds. The vps-setup of killAt has to run for all of that time.
whileRuns() {
  local end=$((SECONDS + $1))
  shift
  until "$@" >/dev/null; do
    ps -o stat= -p $setup | grep -qv Z || { cat "$log"; fail "vps-setup ended before this: $*"; }
    [ $SECONDS -lt $end ] || { cat "$log"; fail "This did not happen in time: $*"; }
    sleep 0.05
  done
}
# When dpkg unpacks the packages of QEMU, they have no accounts yet. Those come later, when it configures them.
unpacks() { pgrep -f '^/usr/bin/dpkg .*--unpack'; }

# killAt STEP COMMAND...: kills vps-setup add when it has begun with this step and the command is done. The answers are on
# stdin, and another VPS than the first one is in the variable name.
killAt() {
  local step=$1
  shift
  say "Killed in the step \"$step\""
  : >"$log"
  sudo VPS_TEST_SMALL=1 "$work/vps-setup" add ${name:+"$name"} >"$log" 2>&1 <&0 &
  local setup=$! code=0
  whileRuns 900 grep -F "$step" "$log" # after a question it is in the same line
  "$@"
  sudo pkill -KILL -x vps-setup || true
  wait $setup || code=$?
  cat "$log"
  is "The end of vps-setup" "$code" 137
}

# --- This computer as the VPS itself

if [ "$command" = whole ]; then
  say "The spare key has to go to another drive"
  truncate -s 64M "$work/stick.img"
  mkfs.ext4 -q "$work/stick.img"
  mkdir "$work/stick"
  sudo mount -o loop "$work/stick.img" "$work/stick"
  whole_answers | sed "s|^$work/stick\$|$work/spare|" | setup 1 add
  hears "is on the drive of Ubuntu"
  setup 0 uninstall --check </dev/null
  same

  whole_answers | killAt "Install Incus and ZFS" whileRuns 600 unpacks
  isQuiet() { ! pgrep -x apt-get; }
  within 600 isQuiet
  echo | killAt "Make accounts and folders" sleep 1
  # Not after some seconds: a fast computer is done with all of it by then.
  echo | killAt "Install the software" whileRuns 600 grep -F 'Downloading cloudflared' "$log"
  within 600 isQuiet
  say "And now to the end"
  echo | setup 0 add
  hears "After a restart"
  sudo test -f /var/lib/vps-host/host-key || fail "This computer has no SSH key"
  sudo cmp /var/lib/vps-host/host-key "$work/stick/vps-spare-key.txt" || sudo grep -q "OPENSSH PRIVATE KEY" "$work/stick/vps-spare-key.txt" || fail "There is no spare key"
  ! grep -q "PRIVATE KEY" "$log" || fail "The private key was on the screen"
  is "Who may read the key" "$(sudo stat -c '%a %U' /var/lib/vps-host/host-key)" "600 root"
  ! pgrep qemu- || fail "There is a virtual machine"

  say "The dashboard answers, and knows this computer"
  sudo cat "$HOME/vps-key.conf" >"$work/device.conf"
  "$work/vps-connect" connect "$work/device.conf" --window >"$work/connect.log" 2>&1 &
  connect=$!
  within 120 isBack
  host '.status.whole' || fail "The dashboard takes this for a virtual machine"
  if api PUT /api/host '{"cpu":2,"minGB":4,"maxGB":4,"restart":true}'; then fail "The dashboard may change the CPU of a real computer"; fi
  sudo incus storage show projects >/dev/null || fail "There is no disk for the projects"
  setup 1 add shop </dev/null
  hears "no other VPS can be on it"

  say "Something of the owner in the same Incus"
  sudo incus storage create mine dir
  sudo incus create --empty mine -s mine

  say "Off and on"
  echo not-the-password | setup 1 stop
  answers_page || fail "A wrong password has turned the VPS off"
  with_password stop
  ! answers_page || fail "The VPS is still on"
  is "vps-control" "$(systemctl is-enabled vps-control)" disabled
  with_password start
  within 120 isBack
  is "vps-control" "$(systemctl is-enabled vps-control)" enabled
  with_password restart
  within 120 isBack
  setup 0 update --older </dev/null
  within 120 isBack
  setup 0 status </dev/null
  grep -qi running "$log"
  setup 3 uninstall --check </dev/null

  say "Everything goes, but not what the owner has in Incus"
  kill $connect
  wait $connect || true
  setup 10 uninstall --yes </dev/null
  hears "These programs stay"
  setup 0 uninstall --check </dev/null
  sudo incus list -f csv -c n | grep -x mine >/dev/null || fail "The machine of the owner is gone"
  ! sudo incus storage show projects >/dev/null 2>&1 || fail "The disk for the projects is still there"
  ! systemctl cat vps-control >/dev/null 2>&1 || fail "The dashboard is still there"
  rm -f "$HOME/vps-key.conf"

  say "The programs and the folders that were there before are the same"
  computer | sort >"$work/after"
  if comm -23 "$work/before" "$work/after" | sed 's/^/< /' | grep -vE "$ubuntu"; then fail "This is gone"; fi
  if comm -13 "$work/before" "$work/after" | grep -E 'vps' | grep -v "$work"; then fail "This is left"; fi
  sudo umount "$work/stick"
  say "All of it works"
  exit
fi

if $isMac; then
  type_answers | killAt "Install the virtual machine program" true
else
  accounts >"$work/accounts"
  type_answers | killAt "Install the virtual machine program" whileRuns 600 unpacks
  # apt-get goes on alone. What its packages make from now on, no vps-setup sees being made, and still it all has to go in the
  # end.
  pgrep -x apt-get >/dev/null || fail "apt-get has ended together with vps-setup, so this shows nothing"
  accounts | cmp - "$work/accounts" || fail "vps-setup was killed too late, when the packages had their accounts, so this shows nothing"
  hasEnded() { ! pgrep -x apt-get; }
  within 600 hasEnded
  accounts | diff "$work/accounts" - || echo "The packages have made these accounts after that"
fi
# From here on it offers to go on, and Enter chooses that.
echo | killAt "Download Ubuntu" sleep 3
echo | killAt "Create the virtual machine" sleep 1
echo | killAt "Install the software" sleep 30
say "And now to the end"
echo | setup 0 add
hears 'vps runs'
sudo test ! -e "$data/vps/seed.iso" || fail "The CD with the private key of the VPS is still there"
sudo test -f "$data/host-key" || fail "This computer has no SSH key"
sudo grep -q "OPENSSH PRIVATE KEY" "$work/spare/vps-spare-key.txt" || fail "There is no spare key"
allowed() { if $isMac; then sudo "$firewall" --listapps | grep -qF "$ours/bin/vps-agent"; else sudo ufw status | grep -q "$port/udp"; fi; }
allowed || fail "The firewall keeps other devices away from the VPS"

say "The command vps, and no VPS that starts by itself"
command_link=/usr/local/bin/vps
installed=/usr/local/libexec/vps-host/vps-setup
unit=vps-machine@vps.service
! $isMac || installed=$ours/bin/vps-setup
is "What vps leads to" "$(readlink $command_link)" "$installed"
isEnabled() {
  if ! $isMac; then systemctl is-enabled $unit || true
  elif [ -e /Library/LaunchDaemons/vps-control.machine.vps.plist ]; then echo enabled
  else echo disabled; fi
}
# starts WANT: whether the VPS starts with this computer
starts() { is "The start with the computer" "$(isEnabled)" "$1"; }
starts disabled

say "The dashboard answers"
# has_address KEY: other devices find the VPS with it
has_address() {
  ! grep -q '10\.213\.76\.' "$1" || fail "The key has an address that only exists inside of this computer"
  grep -q "$own:$port" "$1" || fail "The key does not have the address of this computer, $own"
}
# try_key KEY: nothing else may use this key now
try_key() {
  local address
  for address in 127.0.0.1 "$own"; do
    sed -E "s/^Endpoint = .*/Endpoint = $address:$port/; /^# Endpoints/d" "$1" >"$work/try.conf"
    is "The number of addresses to try" "$(grep -c "$address:$port" "$work/try.conf")" 1
    "$work/vps-connect" try "$work/try.conf"
  done
}
connect=
if sudo test -e "$HOME/vps-key.conf"; then # there is no desktop here, so the key is for another computer
  key=$work/device.conf
  sudo cat "$HOME/vps-key.conf" >"$key"
  has_address "$key"
  try_key "$key"
  "$work/vps-connect" connect "$key" --window >"$work/connect.log" 2>&1 &
  connect=$!
else
  $isMac || fail "There is no key, and no desktop either"
  launchctl print "gui/$(id -u)/vps-control.connect" >/dev/null || fail "There is no key, and VPS Connect does not run"
fi
within 60 answers_page
within 60 isBack
inside 'touch /root/still-here && sync'

say "VPS Agent is connected, and a new key has the address of this computer"
api POST /api/devices "{\"name\":\"phone\",\"person\":$(api GET /api/people | jq -e '.[0].id')}" | jq -er .file >"$work/phone.conf"
has_address "$work/phone.conf"
[ -n "$connect" ] || try_key "$work/phone.conf"

say "More CPU"
is "The CPU of the VPS" "$(inside nproc)" 1
api PUT /api/host '{"cpu":2,"minGB":4,"maxGB":4,"restart":true}'
hasCPU() { isBack && host ".status.cpu == $1"; }
within 400 hasCPU 2
is "The CPU of the VPS" "$(inside nproc)" 2
if api PUT /api/host '{"cpu":99,"minGB":4,"maxGB":4,"restart":true}'; then fail "The VPS may have more than there is"; fi
if api PUT /api/host '{"cpu":2,"minGB":99,"maxGB":99,"restart":true}'; then fail "The VPS may have more than there is"; fi
hasCPU 2 || fail "The refused change did something"

boot() { inside 'cat /proc/sys/kernel/random/boot_id'; }
# shutdowns counts them in the last run of Ubuntu before this one: 1, or 0 when somebody has pulled the plug.
shutdowns() { inside "journalctl -b -1 --no-pager | grep -ci 'reached target.*power off'; true"; }

say "The virtual machine is killed, and comes back"
before=$(boot)
sudo pkill -KILL "$($isMac && echo '^vfkit$' || echo '^qemu-')"
within 400 isBack
[ "$(boot)" != "$before" ] || fail "The virtual machine was not killed"
is "The shutdowns of Ubuntu before that" "$(shutdowns)" 0

if $isMac; then # systemd ends both together, and launchd does not
  say "The program that runs the VPS is killed, and the virtual machine goes with it"
  before=$(boot)
  old=$(pgrep -x vfkit)
  sudo pkill -KILL -f 'vps-agent machine vps'
  isGone() { ! ps -p "$old"; }
  within 10 isGone
  within 400 isBack
  [ "$(boot)" != "$before" ] || fail "The virtual machine did not start again"
  is "The number of virtual machines" "$(pgrep -x vfkit | wc -l | tr -d ' ')" 1
fi

say "The service starts again, and Ubuntu shuts down before"
if $isMac; then sudo launchctl kill SIGTERM system/vps-control.machine.vps; else sudo systemctl restart vps-machine@vps; fi
sleep 5 # until then the dashboard can still answer
within 400 isBack
is "The shutdowns of Ubuntu before that" "$(shutdowns)" 1

say "What the VPS reaches"
# This computer at its own addresses, the network that only it has, and what a cloud tells its computers.
reached=$(inside "for address in https://github.com http://{$own,10.99.0.1,10.99.0.2,10.213.76.1}:8098 http://169.254.169.254; do
  if curl -s -m 20 -o /dev/null \$address; then echo \$address; fi; done")
is "What the VPS reaches" "$reached" https://github.com

say "The commands of vps-setup"
setup 0 status </dev/null
grep -qi running "$log"
before=$(boot)
setup 0 update --older </dev/null
within 60 isBack
is "The start of the VPS after an update of the programs" "$(boot)" "$before"
# The owner types these without sudo, and the program asks for the rights itself.
cd / # which program it starts must not depend on this
vps status </dev/null | tee "$log"
grep -qi running "$log"
vps autostart </dev/null | tee "$log"
grep -qw off "$log" || fail "It does not say that the VPS stays off"
vps autostart on </dev/null
starts enabled
setup 0 update --older </dev/null
starts enabled # an update does not change what the owner has decided
vps autostart off </dev/null
starts disabled
cd - >/dev/null
is "The start of the VPS after all of that" "$(boot)" "$before"

if ! $isMac; then # there was none for a Mac
  say "An update of version 1.0.0, which had no command, and whose VPS started with the computer"
  sudo rm $command_link /etc/vps-host/autostart-decided
  sudo systemctl enable $unit
  setup 0 update --older </dev/null
  hears 'To change that, type: vps autostart on'
  starts disabled
  is "What vps leads to" "$(readlink $command_link)" "$installed"
  is "The start of the VPS after that" "$(boot)" "$before"
fi

say "Another program has the name vps"
sudo rm $command_link
echo 'echo mine' | sudo tee $command_link >/dev/null
setup 0 update --older </dev/null
hears "There is another program at $command_link"
is "The other program" "$(cat $command_link)" 'echo mine'
sudo rm $command_link
setup 0 update --older </dev/null
within 60 isBack

say "Off, on, and both"
echo not-the-password | setup 1 stop
answers_page || fail "A wrong password has turned the VPS off"
with_password stop
! answers_page || fail "The VPS is still on"
with_password start
within 400 isBack
inside 'test -e /root/still-here' || fail "The VPS has lost a file"
before=$(boot)
echo "$password" | vps restart
within 400 isBack
[ "$(boot)" != "$before" ] || fail "The VPS did not start again"
is "The shutdowns of Ubuntu before that" "$(shutdowns)" 1
starts disabled # none of this makes it start with the computer
setup 3 uninstall --check </dev/null

# --- Other VPSs next to the first one. A variable before a function is only for that one call

say "A second VPS"
before=$(boot)
computer | sort >"$work/with-one"
others=$(dirname "$run")
second=$((port + 1))
type_more | setup 0 add web
hears 'web runs'
sudo grep -q "OPENSSH PRIVATE KEY" "$work/spare/vps-spare-key-web.txt" || fail "There is no spare key for the second VPS"
is "The name of the second VPS" "$(run=$others/web inside hostname)" web
port=$second allowed || fail "The firewall keeps other devices away from the second VPS"
is "The start of the first VPS, which shall not notice" "$(boot)" "$before"
setup 0 status </dev/null
is "The number of VPSs that run" "$(sudo pgrep "$($isMac && echo '^vfkit$' || echo '^qemu-')" | wc -l | tr -d ' ')" 2
setup 1 add web </dev/null # there is one already
within 60 isBack # the agent of the first one starts again when that gets another limit

if ! $isMac; then # all have the same user, and only the unit keeps them apart
  say "The second VPS sees nothing of the first one"
  # A virtual machine that runs has shown that its service may use /dev/kvm.
  process=$(systemctl show -p MainPID --value vps-machine@web)
  for folder in /var/lib/vps-host /run/vps-host; do
    is "What it sees in $folder" "$(sudo nsenter -t "$process" -m ls "$folder")" web
    is "What is in $folder" "$(sudo ls "$folder" | grep -xE 'vps|web' | tr '\n' ' ')" "vps web "
  done
  is "The sandbox of its processes" "$(systemctl show -p PrivateUsers -p ProtectProc --value vps-machine@web | sort | tr '\n' ' ')" "invisible yes "
fi

say "Its dashboard opens, and that of the first one again"
isSecond() { isBack && host '.status.vmName == "web"'; }
# show NAME KEY: this computer is connected to that VPS from now on
show() {
  if [ -n "$connect" ]; then
    kill "$connect"
    wait "$connect" || true
    "$work/vps-connect" connect "$2" --window >"$work/connect.log" 2>&1 &
    connect=$!
  else
    "$work/vps-setup" open "$1" </dev/null
  fi
}
if [ -n "$connect" ]; then
  sudo cat "$HOME/vps-key-web.conf" >"$work/web.conf"
  port=$second has_address "$work/web.conf"
  port=$second try_key "$work/web.conf"
fi
show web "$work/web.conf"
within 60 isSecond
# The agent has to tell the VPS who its owner is, before a password counts here. That is a moment after its connection.
with_password stop web
is "The start of the first VPS, after the second one was turned off" "$(boot)" "$before"
with_password start web
within 400 isSecond
show vps "$work/device.conf"
isFirst() { isBack && host '.status.vmName == "vps"'; }
within 60 isFirst

say "The second VPS is deleted, and the first one works on"
# delete_web answers when it is asked, and not at once: that would count as typed by accident.
delete_web() {
  within 120 grep -F 'Type delete to agree' "$log"
  sleep 2
  echo delete
  # A password can only be typed in a real terminal, and there is nothing at Cloudflare.
  within 120 grep -F 'did not take back what it has at Cloudflare' "$log"
  sleep 2
  echo 2 # go on
}
: >"$log"
delete_web | setup 0 delete web
grep -q 'The VPS web is gone' "$log"
within 60 isBack
is "The start of the first VPS" "$(boot)" "$before"
allowed || fail "The firewall keeps other devices away from the first VPS"
same "$work/with-one"

type_more | name=shop killAt "Install the software" sleep 30
sudo test -e "$data/shop/disk.raw" && sudo test -e "$data/vps/disk.raw" || fail "There are not two VPSs, so the end shows less than it should"
is "The start of the first VPS" "$(boot)" "$before"

say "Everything goes, with both VPSs"
if [ -n "$connect" ]; then # it runs in its window, and is not installed here
  kill "$connect"
  wait "$connect" || true
fi
setup 10 uninstall --yes </dev/null
setup 0 uninstall --check </dev/null
setup 10 uninstall --yes </dev/null # once more, with nothing there
rm -f "$HOME/vps-key.conf" # it is the owner's
same
say "All of it works"
