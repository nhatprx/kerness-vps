#!/bin/sh
# Does one step for the functions in the machine of a person, as root there. No text of a person gets into it but as a word
# that steps.go has checked, and all else through its input. The exit codes from 80 on are in steps.go.
# What is deleted here is written with :?, so that a name that is missing can never make it a folder above.
set -eu
lib=/usr/local/lib/kerness
code=/srv/functions           # code/NAME/NUMBER, which a function reads, and NUMBER.cache with what its programs were compiled to
secret=/etc/kerness-functions # secret/NAME/NUMBER.env, which only systemd reads
units=/etc/systemd/system
doors=/run/kerness-functions  # only root gets in, so that no function reaches the door of another one
turns=/run/kerness-steps
step=$1
shift

# turn NAME [remove]: one step at a time for each function. A step that the dashboard has given up can still go on here. So a
# removal ends what such a step waits for, and a step that waits while its function is removed does nothing any more.
turn() {
  mkdir -p $turns
  chmod 700 $turns
  before=$(cat "$turns/$1.removed" 2>/dev/null || true)
  exec 9>>"$turns/$1.lock"
  if [ "${2:-}" = remove ]; then
    systemctl disable -q --now --no-block "fn-$1.socket" 2>/dev/null || true
    until
      systemctl kill -s KILL "fn-$1.service" "fncheck-$1.service" 2>/dev/null || true
      flock -w 1 9
    do :; done
    cat /proc/sys/kernel/random/uuid >"$turns/$1.removed"
  else
    flock 9
    [ "$before" = "$(cat "$turns/$1.removed" 2>/dev/null || true)" ] || exit 83
  fi
}

# unit FILE NAME NUMBER RUNTIME ENTRY MEMORY TIMEOUT CONCURRENCY IDLE [check]
unit() {
  file=$1 name=$2 number=$3 runtime=$4 entry=$5 memory=$6 timeout=$7 most=$8 idle=$9
  check=${10:-}
  case $runtime in
    node) program="/usr/local/bin/node $lib/run.mjs" ;;
    python) program="/usr/bin/python3 $lib/run.py" ;;
    *) exit 2 ;;
  esac
  folder=$code/$name/$number
  # Only the check writes to the cache, before anybody calls the function. What a visitor can make a function write would
  # otherwise run in all later calls and versions.
  if [ -n "$check" ]; then
    cache=/var/cache/fncheck-$name access="CacheDirectory=fncheck-$name"
  else
    cache=$folder.cache access="BindReadOnlyPaths=-$folder.cache"
  fi
  {
    # The user is made from the name, because Linux has no room for a long one. It is the same for the check, because Node.js
    # has a cache for each user.
    cat <<UNIT
[Unit]
Description=Function $name, version $number
StartLimitIntervalSec=0

[Service]
ExecStart=$program${check:+ $check}
WorkingDirectory=$folder
Environment=KERNESS_ENTRY=$folder/$entry KERNESS_TIMEOUT=$timeout KERNESS_CONCURRENCY=$most KERNESS_IDLE=$idle
Environment=HOME=/tmp NODE_ENV=production NODE_COMPILE_CACHE=$cache/node
Environment=PYTHONPYCACHEPREFIX=$cache/python PYTHONPATH=$folder/.kerness-packages PYTHONUNBUFFERED=1
EnvironmentFile=$secret/$name/$number.env
DynamicUser=yes
User=fn-$(printf %s "$name" | sha256sum | cut -c 1-16)
MemoryMax=${memory}M
MemorySwapMax=0
TasksMax=128
OOMPolicy=kill
KillMode=mixed
TimeoutStopSec=$((timeout + 5))
NoNewPrivileges=yes
CapabilityBoundingSet=
ProtectHome=yes
PrivateTmp=yes
RestrictSUIDSGID=yes
# The other functions of the same person are none of its business.
TemporaryFileSystem=/srv:ro
BindReadOnlyPaths=$folder
$access
InaccessiblePaths=-$doors -$turns
UNIT
    [ -z "$check" ] || printf 'Type=oneshot\nTimeoutStartSec=%s\n' $((timeout > 30 ? timeout : 30))
  } >"$file.new"
  mv "$file.new" "$file"
}

case $step in
setup) # the programs that run functions come as a tar file. What runs already keeps the old ones
  turn _setup
  rm -rf /usr/local/lib/kerness.new
  mkdir -p $lib.new $lib $code $secret
  chmod 711 $code
  chmod 700 $secret
  tar -x -f - -C $lib.new --no-same-owner
  chmod 644 $lib.new/*
  for file in $lib.new/*; do mv "$file" $lib/; done
  rmdir $lib.new
  ;;
state) # which functions are here, each with its version
  for file in $units/fn-*.service; do
    [ -e "$file" ] || continue
    name=${file##*/fn-}
    name=${name%.service}
    number=$(sed -n 's/^Description=Function .*, version \([0-9]*\)$/\1/p' "$file")
    [ ! -d "$code/$name/$number" ] || echo "$name $number"
  done
  ;;
code) # NAME NUMBER: a tar file with the finished code
  name=$1 number=$2
  turn "$name"
  rm -rf "/srv/functions/${name:?}/${number:?}.new" "/srv/functions/${name:?}/${number:?}"
  mkdir -p "$code/$name/$number.new"
  chmod 755 "$code/$name" "$code/$name/$number.new"
  if ! tar -x -f - -C "$code/$name/$number.new" --no-same-owner --no-same-permissions; then
    rm -rf "/srv/functions/${name:?}/${number:?}.new"
    [ "$(df --output=avail -k $code | tail -n 1)" -gt 1024 ] || exit 81
    exit 82
  fi
  chmod -R u=rwX,go=rX "$code/$name/$number.new"
  mv "$code/$name/$number.new" "$code/$name/$number"
  ;;
again) # NAME OLD NUMBER: the same code once more, which takes no space
  turn "$1"
  [ -d "$code/$1/$2" ] || exit 83
  rm -rf "/srv/functions/${1:?}/${3:?}"
  cp -al "$code/$1/$2" "$code/$1/$3"
  ;;
check) # NAME NUMBER RUNTIME ENTRY MEMORY TIMEOUT CONCURRENCY IDLE, and the variables: whether this version can start
  name=$1 number=$2
  turn "$name"
  [ -d "$code/$name/$number" ] || exit 83
  [ -f "$code/$name/$number/$4" ] || exit 84
  mkdir -p "$secret/$name"
  (umask 077 && cat >"$secret/$name/$number.env.new")
  mv "$secret/$name/$number.env.new" "$secret/$name/$number.env"
  check=fncheck-$name.service
  # A check that was given up can still run.
  systemctl kill -s KILL "$check" 2>/dev/null || true
  systemctl stop "$check" 2>/dev/null || true
  rm -rf "/var/cache/private/fncheck-${name:?}" "/var/cache/fncheck-${name:?}" "/srv/functions/${name:?}/${number:?}.cache"
  unit "$units/$check" "$@" check
  check=fncheck-$name.service
  systemctl daemon-reload
  result=0
  systemctl start "$check" 2>/dev/null || result=$?
  id=$(systemctl show -P InvocationID "$check")
  why=$(systemctl show -P Result "$check")
  journalctl --sync 2>/dev/null || true
  [ -z "$id" ] || journalctl -q --no-pager -o cat -n 200 "_SYSTEMD_INVOCATION_ID=$id" >&2 || true
  rm -f "/etc/systemd/system/fncheck-${name:?}.service"
  systemctl reset-failed "$check" 2>/dev/null || true
  systemctl daemon-reload
  filled=/var/cache/private/fncheck-$name
  if [ $result = 0 ] && [ -d "$filled" ]; then
    mv "$filled" "$code/$name/$number.cache"
    chown -hR root:root "$code/$name/$number.cache"
    chmod -R u=rwX,go=rX "$code/$name/$number.cache"
  fi
  rm -rf "/var/cache/private/fncheck-${name:?}" "/var/cache/fncheck-${name:?}"
  [ $result != 0 ] || exit 0
  case $why in
    oom-kill) exit 85 ;;
    timeout) exit 86 ;;
    *) exit 87 ;;
  esac
  ;;
live) # the same words as for check: what was checked is for everybody now
  name=$1
  turn "$name"
  [ -d "$code/$name/$2" ] && [ -f "$secret/$name/$2.env" ] || exit 83
  unit "$units/fn-$name.service" "$@"
  # The second door is for the schedule.
  cat >"$units/fn-$name.socket.new" <<UNIT
[Unit]
Description=Door of function $name

[Socket]
ListenStream=$doors/$name.visit.sock
ListenStream=$doors/$name.schedule.sock
DirectoryMode=0700
SocketMode=0600
Backlog=256
# A function that ends at once must not lose its door. systemd slows down instead.
TriggerLimitIntervalSec=0

[Install]
WantedBy=sockets.target
UNIT
  isNew=
  cmp -s "$units/fn-$name.socket.new" "$units/fn-$name.socket" || isNew=yes
  mv "$units/fn-$name.socket.new" "$units/fn-$name.socket"
  systemctl daemon-reload
  systemctl enable -q "fn-$name.socket"
  if [ -n "$isNew" ] || ! systemctl is-active -q "fn-$name.socket"; then
    systemctl stop "fn-$name.socket" "fn-$name.service"
    systemctl reset-failed "fn-$name.socket" "fn-$name.service" 2>/dev/null || true
    systemctl start "fn-$name.socket"
  else
    # Who is being answered gets the answer, and who comes meanwhile waits at the door for the new version.
    systemctl stop --no-block "fn-$name.service"
  fi
  ;;
prune) # NAME and the versions to keep
  name=$1
  turn "$name"
  shift
  for path in "$code/$name"/* "$secret/$name"/*; do
    number=${path##*/}
    number=${number%%.*}
    case " $* " in
      *" $number "*) ;;
      *) rm -rf "/srv/functions/${name:?}/${path##*/}" "/etc/kerness-functions/${name:?}/${path##*/}" ;;
    esac
  done
  ;;
remove) # NAME
  name=$1
  turn "$name" remove
  systemctl disable -q --now "fn-$name.socket" 2>/dev/null || true
  systemctl kill -s KILL "fn-$name.service" "fncheck-$name.service" 2>/dev/null || true
  systemctl stop "fn-$name.service" "fncheck-$name.service" 2>/dev/null || true
  rm -f "/etc/systemd/system/fn-${name:?}.socket" "/etc/systemd/system/fn-${name:?}.service" \
    "/etc/systemd/system/fncheck-${name:?}.service" "/run/kerness-functions/${name:?}.visit.sock" \
    "/run/kerness-functions/${name:?}.schedule.sock"
  systemctl daemon-reload
  systemctl reset-failed "fn-$name.socket" "fn-$name.service" 2>/dev/null || true
  rm -rf "/srv/functions/${name:?}" "/etc/kerness-functions/${name:?}" "/var/cache/private/fncheck-${name:?}" \
    "/var/cache/fncheck-${name:?}"
  ;;
output) # NAME LINES: what it has printed, and what systemd says about it
  journalctl -q --no-pager -o short-iso -n "$2" -u "fn-$1.service"
  ;;
call) # NAME METHOD PATH TYPE SECONDS DOOR MOST, and the body. DOOR is "visit" or "schedule"
  name=$1 method=$2 path=$3 type=$4 seconds=$5 door=$6 most=$7
  answer=$(mktemp /tmp/call.XXXXXX)
  trap 'rm -f "${answer:?}"' EXIT
  result=0
  # The status and the time come first, then the answer.
  curl -sS -g --path-as-is --noproxy '*' -X "$method" -m "$seconds" --max-filesize 20000000 --data-binary @- -H "Content-Type: $type" \
    -H 'Expect:' -o "$answer" -w '%{http_code} %{time_total}\n' \
    --unix-socket "$doors/$name.$door.sock" "http://localhost$path" 2>/dev/null || result=$?
  case $result in
    0) head -c "$most" "$answer" ;;
    28) exit 88 ;;
    63) exit 89 ;;
    *) exit 90 ;;
  esac
  ;;
*) exit 2 ;;
esac
