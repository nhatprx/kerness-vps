#!/bin/bash
# Makes a real VPS on this computer with vps-setup, uses it, breaks it, and removes it again, as an owner would.
#
#   deploy/test-host.sh try FOLDER       FOLDER has vps-setup and vps-connect from deploy/build.sh, for this computer
#   deploy/test-host.sh whole FOLDER     the same without a virtual machine: this computer becomes the VPS. It needs no KVM
#   deploy/test-host.sh refused FOLDER   for a computer without KVM: vps-setup has to say no, and to leave nothing
#   deploy/test-host.sh logs             after a failure: what the services and the VPS say
#
# Only for a computer that is thrown away afterwards, with Ubuntu 26.04. Without KVM "try" fails: a job that tests nothing
# must not look like one that passed.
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

run=/run/vps-host/vps
port=51820
if [ "$command" = logs ]; then
  systemctl status 'vps-*' --no-pager || true
  sudo journalctl -u 'vps-*' --no-pager | tail -n 300
  sudo ls -lR /etc/vps-host /var/lib/vps-host /var/lib/vps-host-agent "$run" || true
  say "The console of the VPS"
  sudo timeout 5 python3 -c 'import socket, sys
s = socket.socket(socket.AF_UNIX)
s.connect(sys.argv[1])
s.sendall(b"all\n")
while text := s.recv(65536): sys.stdout.buffer.write(text); sys.stdout.flush()' "$run/console.sock" | tail -n 200 || true
  exit
fi

work=$(mktemp -d)
arch=$(dpkg --print-architecture)
for program in vps-setup vps-connect; do install -m 755 "$2/$program-linux-$arch" "$work/$program"; done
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
# type_answers: a virtual machine, the usual name, the password twice, a folder of its own for the spare key, and Enter to install
type_answers() { printf '1\n\n%s\n%s\nAnother folder\n%s\n\n' "$password" "$password" "$work/spare"; }
# whole_answers: the whole PC, the password twice, Enter for the page with the key, a folder on another drive, and Enter to install
whole_answers() { printf '2\n%s\n%s\n\nAnother folder\n%s\n\n' "$password" "$password" "$work/stick"; }
# with_password ARGUMENTS...: setup 0, for a command that asks for the password of the dashboard
with_password() { echo "$password" | setup 0 "$@"; }

# computer lists what an installation could leave. Only names, owners and rights: a time or a cache may change.
computer() {
  sudo find /etc /home /opt /root /srv /usr /var/lib /var/spool -xdev \
    \( -path /home/runner/work -o -path /home/runner/actions-runner -o -path '/home/runner/*/_diag' -o -path /var/lib/apt -o -path /var/lib/docker -o -path /var/lib/containerd \) -prune \
    -o -printf 'file %p %y %m %U:%G\n'
  sudo find /run /tmp /var/tmp /var/log /var/cache -xdev -name '*vps*' ! -path "$work*" -printf 'file %p\n'
  getent passwd | sed 's/^/user /'
  getent group | sed 's/^/group /'
  dpkg-query -W -f 'package ${Package}:${Architecture} ${db:Status-Status}\n' # no version: QEMU can need a newer library, which then stays
  systemctl list-unit-files --no-legend --plain | awk '{ print "unit", $1, $2 }'
  systemctl list-units --all --no-legend --plain 'vps*' | awk '{ print "loaded", $1, $3 }'
  pgrep -l '^(vps-|qemu)' | sed 's/^[0-9]*/process/' || true
  sudo ufw status | sed 's/^/firewall /'
}
# These come from the work of Ubuntu itself: a package that was there for a moment lets it make its lists again.
ubuntu='^. file (/etc/(ld\.so\.cache|mailcap)|/usr/(lib|share)/.*(\.cache|\.pyc|__pycache__)|/var/lib/(dpkg|systemd|update-notifier|PackageKit|fwupd|logrotate|private|cloud|waagent|snapd)/[^ ]*) '
same() {
  computer | sort >"$work/after"
  # Not in one line with grep: diff has the exit code 1 when it finds something, and with pipefail that would look like nothing.
  diff "$work/before" "$work/after" >"$work/changes" || [ $? = 1 ] || fail "Could not compare"
  if grep '^[<>]' "$work/changes" | grep -vE "$ubuntu"; then
    fail "This is not as it was before (< is gone, > is new)"
  fi
}

if [ "$command" = refused ]; then
  [ ! -e /dev/kvm ] || fail "This computer has KVM, so it can do more than this: deploy/test-host.sh try"
  computer | sort >"$work/before"
  type_answers | setup 1 add
  grep -qi virtuali "$log" || fail "It does not say that the virtualisation is missing"
  setup 0 uninstall --check </dev/null
  same
  say "It says no, and leaves nothing"
  exit
fi

[ "$command" = whole ] || sudo sh -c ': <>/dev/kvm' || fail "This computer has no KVM, so nothing of a VPS can be tested here"

# --- What asks the VPS

own=$(ip -4 route get 1.1.1.1 | sed -n 's/.* src \([0-9.]*\).*/\1/p')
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
        except TimeoutError:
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
inside() { sudo timeout 400 python3 "$work/console.py" "$run/console.sock" "$password" "$1"; }

# --- Something that only this computer reaches: what a container without a published port is

say "A network for this computer alone"
sudo ip netns add not-for-vps
sudo ip link add not-for-vps type veth peer name eth0 netns not-for-vps
sudo ip addr add 10.99.0.1/24 dev not-for-vps
sudo ip link set not-for-vps up
sudo ip -n not-for-vps addr add 10.99.0.2/24 dev eth0
sudo ip -n not-for-vps link set eth0 up
mkdir "$work/web"
echo secret >"$work/web/index.html"
sudo ip netns exec not-for-vps python3 -m http.server --directory "$work/web" 8098 >/dev/null 2>&1 &
python3 -m http.server --directory "$work/web" 8098 >/dev/null 2>&1 &
server=$!
trap 'sudo ip netns pids not-for-vps | xargs -r sudo kill; kill $server; sudo ip netns del not-for-vps' EXIT
for address in "$own" 10.99.0.2; do within 20 curl -sf -m 2 "http://$address:8098/"; done # or the test below shows nothing

say "Before"
sudo apt-get update -qq
command -v ufw >/dev/null || sudo apt-get install -y -qq ufw >/dev/null
sudo ufw --force enable # a firewall that is on needs a rule for the VPS, and has to lose it again
sudo systemctl daemon-reload # GitHub adds a swap file to /etc/fstab after the start, and systemd makes its unit when it next reads its files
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

# killAt STEP COMMAND...: kills vps-setup when it has begun with this step and the command is done. The answers are on stdin.
killAt() {
  local step=$1
  shift
  say "Killed in the step \"$step\""
  : >"$log"
  sudo VPS_TEST_SMALL=1 "$work/vps-setup" add >"$log" 2>&1 <&0 &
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
  echo | killAt "Install the software" sleep 20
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

accounts >"$work/accounts"
type_answers | killAt "Install the virtual machine program" whileRuns 600 unpacks
# apt-get goes on alone. What its packages make from now on, no vps-setup sees being made, and still it all has to go in the end.
pgrep -x apt-get >/dev/null || fail "apt-get has ended together with vps-setup, so this shows nothing"
accounts | cmp - "$work/accounts" || fail "vps-setup was killed too late, when the packages had their accounts, so this shows nothing"
hasEnded() { ! pgrep -x apt-get; }
within 600 hasEnded
accounts | diff "$work/accounts" - || echo "The packages have made these accounts after that"
# From here on it offers to go on, and Enter chooses that.
echo | killAt "Download Ubuntu" sleep 3
echo | killAt "Create the virtual machine" sleep 1
echo | killAt "Install the software" sleep 30
say "And now to the end"
echo | setup 0 add
grep -q 'vps runs' "$log"
sudo test ! -e /var/lib/vps-host/vps/seed.iso || fail "The CD with the private key of the VPS is still there"
sudo test -f /var/lib/vps-host/host-key || fail "This computer has no SSH key"
sudo grep -q "OPENSSH PRIVATE KEY" "$work/spare/vps-spare-key.txt" || fail "There is no spare key"
sudo ufw status | grep -q "$port/udp" || fail "The firewall keeps other devices away from the VPS"

say "The command vps, and no VPS that starts by itself"
command_link=/usr/local/bin/vps
installed=/usr/local/libexec/vps-host/vps-setup
unit=vps-machine@vps.service
is "What vps leads to" "$(readlink $command_link)" $installed
# starts WANT: whether the VPS starts with this computer
starts() { is "The start with the computer" "$(systemctl is-enabled $unit || true)" "$1"; }
starts disabled
is "The VPS" "$(systemctl is-active $unit)" active

say "The dashboard answers"
key=$work/device.conf
# There is no desktop here, so the key is for another computer.
sudo cat "$HOME/vps-key.conf" >"$key"
! grep -q '10\.213\.76\.' "$key" || fail "The key has an address that only exists inside of this computer"
grep -q "$own:$port" "$key" || fail "The key does not have the address of this computer, $own"
for address in 127.0.0.1 "$own"; do
  sed -E "s/^Endpoint = .*/Endpoint = $address:$port/; /^# Endpoints/d" "$key" >"$work/try.conf"
  is "The number of addresses to try" "$(grep -c "$address:$port" "$work/try.conf")" 1
  "$work/vps-connect" try "$work/try.conf"
done
"$work/vps-connect" connect "$key" --window >"$work/connect.log" 2>&1 &
connect=$!
within 60 answers_page
within 60 isBack
inside 'touch /root/still-here && sync'

say "VPS Agent is connected, and a new key has the address of this computer"
api POST /api/devices "{\"name\":\"phone\",\"person\":$(api GET /api/people | jq -e '.[0].id')}" | jq -er .file >"$work/phone.conf"
grep -q "$own:$port" "$work/phone.conf" || fail "The new key does not have the address $own"
! grep -q '10\.213\.76\.' "$work/phone.conf" || fail "The new key has an address that only exists inside of this computer"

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

say "QEMU is killed, and comes back"
before=$(boot)
sudo pkill -KILL '^qemu-'
within 400 isBack
[ "$(boot)" != "$before" ] || fail "QEMU was not killed"
is "The shutdowns of Ubuntu before that" "$(shutdowns)" 0

say "The service starts again, and Ubuntu shuts down before"
sudo systemctl restart vps-machine@vps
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

say "An update of version 1.0.0, which had no command, and whose VPS started with the computer"
sudo rm $command_link /etc/vps-host/autostart-decided
sudo systemctl enable $unit
setup 0 update --older </dev/null
hears 'To change that, type: vps autostart on'
starts disabled
is "What vps leads to" "$(readlink $command_link)" $installed
is "The start of the VPS after that" "$(boot)" "$before"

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

say "Everything goes"
kill $connect # it runs in its window, and is not installed here
wait $connect || true
setup 10 uninstall --yes </dev/null
setup 0 uninstall --check </dev/null
setup 10 uninstall --yes </dev/null # once more, with nothing there
rm -f "$HOME/vps-key.conf" # it is the owner's
same
say "All of it works"
