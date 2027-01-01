#!/bin/sh
# Does one step for the functions in the machine of a person, as root there. No text of a person gets into it but as a word
# that steps.go has checked, and all else through its input. The exit codes from 80 on are in steps.go.
# What is deleted here is written with :?, so that a name that is missing can never make it a folder above.
set -eu
lib=/usr/local/lib/kerness
code=/srv/functions           # code/NAME/NUMBER, which a function reads
secret=/etc/kerness-functions # secret/NAME/NUMBER.env, which only systemd reads
units=/etc/systemd/system
step=$1
shift

# unit FILE NAME NUMBER RUNTIME ENTRY MEMORY TIMEOUT CONCURRENCY IDLE PORT [check]
unit() {
  file=$1 name=$2 number=$3 runtime=$4 entry=$5 memory=$6 timeout=$7 most=$8 idle=$9
  shift 9
  port=$1 check=${2:-}
  case $runtime in
    node) program="/usr/local/bin/node $lib/run.mjs" ;;
    python) program="/usr/bin/python3 $lib/run.py" ;;
    *) exit 2 ;;
  esac
  folder=$code/$name/$number
  {
    # The name of the user is short, because Linux has no room for a long one. It is the same for the check, which fills the
    # cache for the first visitor.
    cat <<UNIT
[Unit]
Description=Function $name, version $number
StartLimitIntervalSec=0

[Service]
ExecStart=$program${check:+ $check}
WorkingDirectory=$folder
Environment=KERNESS_ENTRY=$folder/$entry KERNESS_TIMEOUT=$timeout KERNESS_CONCURRENCY=$most KERNESS_IDLE=$idle
Environment=HOME=/tmp NODE_ENV=production NODE_COMPILE_CACHE=/var/cache/fn-$name/node
Environment=PYTHONPYCACHEPREFIX=/var/cache/fn-$name/python PYTHONPATH=$folder/.kerness-packages PYTHONUNBUFFERED=1
EnvironmentFile=$secret/$name/$number.env
DynamicUser=yes
User=fn-$port
CacheDirectory=fn-$name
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
UNIT
    [ -z "$check" ] || printf 'Type=oneshot\nTimeoutStartSec=%s\n' $((timeout > 30 ? timeout : 30))
  } >"$file.new"
  mv "$file.new" "$file"
}

case $step in
setup) # the programs that run functions come as a tar file. What runs already keeps the old ones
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
  [ -d "$code/$1/$2" ] || exit 83
  rm -rf "/srv/functions/${1:?}/${3:?}"
  cp -al "$code/$1/$2" "$code/$1/$3"
  ;;
check) # NAME NUMBER RUNTIME ENTRY MEMORY TIMEOUT CONCURRENCY IDLE PORT, and the variables: whether this version can start
  name=$1 number=$2
  [ -d "$code/$name/$number" ] || exit 83
  [ -f "$code/$name/$number/$4" ] || exit 84
  mkdir -p "$secret/$name"
  (umask 077 && cat >"$secret/$name/$number.env.new")
  mv "$secret/$name/$number.env.new" "$secret/$name/$number.env"
  check=fncheck-$name.service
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
  [ $result != 0 ] || exit 0
  case $why in
    oom-kill) exit 85 ;;
    timeout) exit 86 ;;
    *) exit 87 ;;
  esac
  ;;
live) # the same words as for check: what was checked is for everybody now
  name=$1
  [ -f "$secret/$name/$2.env" ] || exit 83
  unit "$units/fn-$name.service" "$@"
  # The second door is for the schedule. Nobody but root gets to it.
  cat >"$units/fn-$name.socket.new" <<UNIT
[Unit]
Description=Door of function $name

[Socket]
ListenStream=127.0.0.1:$port
ListenStream=/run/kerness-functions/$name.sock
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
  systemctl disable -q --now "fn-$name.socket" 2>/dev/null || true
  systemctl kill -s KILL "fn-$name.service" "fncheck-$name.service" 2>/dev/null || true
  systemctl stop "fn-$name.service" "fncheck-$name.service" 2>/dev/null || true
  rm -f "/etc/systemd/system/fn-${name:?}.socket" "/etc/systemd/system/fn-${name:?}.service" \
    "/etc/systemd/system/fncheck-${name:?}.service" "/run/kerness-functions/${name:?}.sock"
  systemctl daemon-reload
  systemctl reset-failed "fn-$name.socket" "fn-$name.service" 2>/dev/null || true
  rm -rf "/srv/functions/${name:?}" "/etc/kerness-functions/${name:?}" "/var/cache/private/fn-${name:?}" "/var/cache/fn-${name:?}"
  ;;
output) # NAME LINES: what it has printed, and what systemd says about it
  journalctl -q --no-pager -o short-iso -n "$2" -u "fn-$1.service"
  ;;
call) # NAME METHOD PATH TYPE SECONDS DOOR MOST, and the body. DOOR is the port, or "schedule"
  name=$1 method=$2 path=$3 type=$4 seconds=$5 door=$6 most=$7
  answer=$(mktemp /tmp/call.XXXXXX)
  trap 'rm -f "${answer:?}"' EXIT
  if [ "$door" = schedule ]; then
    set -- --unix-socket "/run/kerness-functions/$name.sock" "http://localhost$path"
  else
    set -- "http://localhost:$door$path"
  fi
  result=0
  # The status and the time come first, then the answer.
  curl -sS -g --path-as-is --noproxy '*' -X "$method" -m "$seconds" --max-filesize 20000000 --data-binary @- -H "Content-Type: $type" \
    -H 'Expect:' -o "$answer" -w '%{http_code} %{time_total}\n' "$@" 2>/dev/null || result=$?
  case $result in
    0) head -c "$most" "$answer" ;;
    28) exit 88 ;;
    63) exit 89 ;;
    *) exit 90 ;;
  esac
  ;;
*) exit 2 ;;
esac
