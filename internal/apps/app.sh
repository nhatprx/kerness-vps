#!/bin/sh
# One step of a deployment. It runs as root inside a project, never on the VPS itself, and so do all the programs that it
# starts. What comes from the repository has no more power here than its owner has in the project anyway.
#
# Results go to stdout, and everything for the log to stderr. The exit codes from 90 on are in steps.go.
set -eu
export LC_ALL=C BUILDKIT_PROGRESS=plain
umask 077
dir=/var/lib/vps-app
command=$1
shift
# A step can still run here after the dashboard has restarted, and two at once would undo each other's work.
case $command in state | output) ;; *)
  exec 9>/run/vps-app.lock
  flock -w 120 9 || exit 97
  ;;
esac

compose() { docker compose --progress plain "$@"; }
fail() {
  echo "$2" >&2
  exit "$1"
}

# answers PORT: any answer in HTTP counts, also an error. To connect is not enough, because Docker takes connections for
# an app that does not listen yet.
answers() {
  code=$(curl -s -o /dev/null -m 5 --noproxy '*' -w '%{http_code}' "http://127.0.0.1:$1/") || true
  [ "$code" != 000 ]
}

# clock sets now, in milliseconds. The time of day can jump, this one cannot.
clock() {
  read -r now _ </proc/uptime
  now=${now%.*}${now#*.}0
}

# await PORT SECONDS PROJECT [MODEL]: until the app of this project of Compose answers. It does not wait for one that has
# ended, but nobody can tell when a container uses the network of the machine itself.
await() {
  end=$(($(date +%s) + $2))
  gone=0
  isHost=false
  [ -z "${4:-}" ] || ! grep -q '"network_mode":"host"' "$4" || isHost=true
  until answers "$1"; do
    if $isHost || docker ps -q --filter status=running --filter "label=com.docker.compose.project=$3" --filter "publish=$1" | grep -q .; then
      gone=0
    else
      gone=$((gone + 1))
    fi
    [ $gone -lt 30 ] || { last_words "$3"; exit 91; }
    [ "$(date +%s)" -lt $end ] || { last_words "$3"; exit 90; }
    sleep 0.3
  done
}

last_words() {
  echo "The last output of the app:" >&2
  compose -p "$1" logs --no-color --tail 100 >&2 || true
}

# redirect PORT SLOT: leads visitors of this port to the container in this slot, and to none of them with slot 0. The
# rules change as a whole, and connections that are open stay with the container that they have.
redirect() {
  rule=
  [ "$2" = 0 ] || rule="-A VPS-APP -p tcp --dport $1 -j DNAT --to-destination 127.0.0.1:6100$2"
  printf '*nat\n:VPS-APP - [0:0]\n%s\nCOMMIT\n' "$rule" | iptables-restore -w --noflush
  iptables -w -t nat -C OUTPUT -d 127.0.0.1/32 -p tcp -j VPS-APP 2>/dev/null || iptables -w -t nat -A OUTPUT -d 127.0.0.1/32 -p tcp -j VPS-APP
}

# compose_file FOLDER
compose_file() {
  for name in compose.yaml compose.yml docker-compose.yaml docker-compose.yml; do
    [ ! -f "$1/$name" ] || { echo "$name"; return; }
  done
  return 1
}

# files VERSION: puts the code of a version into the folder where Compose runs. It is the same folder for all versions,
# and what is not from the repository stays, because an app may keep its data in a folder next to its code.
files() {
  [ -f "$dir/versions/$1.tar" ] || fail 92 "The files of version $1 are not in the project"
  mkdir -p "$dir/run"
  chmod 755 "$dir" "$dir/run"
  tar -tf "$dir/versions/$1.tar" | sort >"$dir/files.new"
  if [ -f "$dir/files" ]; then
    comm -23 "$dir/files" "$dir/files.new" | while IFS= read -r name; do
      case $name in */) ;; *) rm -f -- "$dir/run/$name" ;; esac
    done
  fi
  mv "$dir/files.new" "$dir/files"
  tar -x --no-same-owner -f "$dir/versions/$1.tar" -C "$dir/run"
}

has_docker() { docker compose version && docker buildx version && command -v curl && command -v iptables; } >/dev/null 2>&1
has_systemd() { [ -d /run/systemd/system ]; }

# docker_settings: the same as in internal/project/ready.sh, for a project that has none of its own. What runs keeps its old
# ones until Docker starts again. An option of the program that is also in the file would keep it from starting.
docker_settings() {
  [ ! -e /etc/docker/daemon.json ] || return 0
  ! cat /proc/[0-9]*/cmdline 2>/dev/null | tr '\0' '\n' | grep -qE -e '^--(log-driver|log-opt|registry-mirror|config-file)(=|$)' || return 0
  mkdir -p /etc/docker
  cat >/etc/docker/daemon.json.new <<'END'
{
  "log-driver": "json-file",
  "log-opts": {"max-size": "10m", "max-file": "3"},
  "registry-mirrors": ["http://192.0.2.1:5000"]
}
END
  chmod 644 /etc/docker/daemon.json.new
  mv /etc/docker/daemon.json.new /etc/docker/daemon.json
}

case $command in
setup) # reads this script, which also has to run when the project starts
  mkdir -p "$dir/versions"
  chmod 755 "$dir"
  cat >"$dir/app.sh.new"
  mv "$dir/app.sh.new" "$dir/app.sh"
  docker_settings
  if ! has_docker; then
    echo "Installing Docker in the project. This happens once." >&2
    ! command -v docker >/dev/null || dpkg -s docker.io >/dev/null 2>&1 || fail 93 "There is a Docker in the project that is not from its operating system, and that has no Compose or Buildx"
    case $(. /etc/os-release && echo "$ID") in
      ubuntu) packages="docker.io docker-compose-v2 docker-buildx" ;;
      debian) packages="docker.io docker-cli docker-compose docker-buildx" ;;
      *) fail 93 "This operating system has no Docker that the VPS knows" ;;
    esac
    tries=0
    until getent hosts deb.debian.org >/dev/null; do
      tries=$((tries + 1))
      [ $tries != 30 ] || fail 93 "The project does not reach the internet"
      sleep 1
    done
    export DEBIAN_FRONTEND=noninteractive
    apt="apt-get -qq -o Acquire::http::Timeout=15 -o Acquire::Retries=3 -o DPkg::Lock::Timeout=300"
    $apt update >&2
    # shellcheck disable=SC2086
    $apt install -y --no-install-recommends $packages ca-certificates curl iptables >/dev/null
    has_docker || fail 93 "Docker does not work after its installation"
  fi
  if has_systemd; then
    systemctl is-active --quiet docker || systemctl enable --now docker >&2
    cat >/etc/systemd/system/vps-app.service <<'UNIT'
[Unit]
Description=The app that VPS Control runs in this project
After=docker.service
Wants=docker.service

[Service]
Type=oneshot
RemainAfterExit=yes
ExecStart=/bin/sh /var/lib/vps-app/app.sh boot

[Install]
WantedBy=multi-user.target
UNIT
    systemctl daemon-reload
    systemctl enable --quiet vps-app.service
  fi
  tries=0
  until docker info >/dev/null 2>&1; do
    tries=$((tries + 1))
    [ $tries != 60 ] || fail 93 "Docker does not start in the project"
    sleep 1
  done
  docker network inspect vps-app >/dev/null 2>&1 || docker network create vps-app >/dev/null
  ;;

boot) # Docker starts most containers by itself, but not those of Compose without "restart"
  [ -f "$dir/live" ] || exit 0
  read -r kind _ slot port <"$dir/live"
  if [ "$kind" = docker ]; then
    redirect "$port" "$slot"
  else
    compose -p vps-app -f "$dir/live.json" up -d --no-build
  fi
  ;;

state) # KIND VERSION SLOT PORT of what runs, or nothing
  [ ! -f "$dir/live" ] || cat "$dir/live"
  ;;

code) # VERSION FOLDER KIND: reads the code as a tar file, and answers how to run it
  rm -rf "$dir/build"
  mkdir "$dir/build"
  cat >"$dir/versions/$1.tar"
  tar -x --no-same-owner -f "$dir/versions/$1.tar" -C "$dir/build"
  [ -d "$dir/build/$2" ] || fail 94 "The repository has no folder $2"
  if [ "$3" != docker ] && name=$(compose_file "$dir/build/$2"); then
    echo "Found $name" >&2
    echo compose
  elif [ "$3" != compose ] && [ -f "$dir/build/$2/Dockerfile" ]; then
    echo "Found Dockerfile" >&2
    echo docker
  else
    fail 95 "There is no Dockerfile or compose.yaml in this folder"
  fi
  ;;

image) # VERSION FOLDER
  cd "$dir/build/$2"
  docker build -t "vps-app:$1" . >&2
  ;;

model) # build|run FOLDER: reads the variables, and answers with the Compose file, in which everything is filled in
  cd "$dir/$1/$2"
  file=$(compose_file .)
  env=$(mktemp)
  trap 'rm -f "$env"' EXIT
  cat >"$env"
  set -- --env-file "$env"
  [ ! -f .env ] || set -- --env-file .env "$@"
  docker compose -p vps-app --project-directory . "$@" -f "$file" config --format json
  ;;

images) # reads a model, and gets all that it needs, so that the change itself is short
  cat >"$dir/next.json"
  compose -p vps-app -f "$dir/next.json" build >&2
  compose -p vps-app -f "$dir/next.json" pull --ignore-buildable --policy missing >&2
  ;;

free) # PORT: fails when a program answers there that is not from here
  ! answers "$1" || fail 96 "Another program in the project answers on port $1 already"
  ;;

start) # SLOT SECONDS: reads the model of a container. It runs next to the one that visitors see
  docker volume create vps-app-data >/dev/null
  compose -p "vps-app-$1" -f - up -d --no-build --force-recreate --remove-orphans >&2
  await "6100$1" "$2" "vps-app-$1"
  ;;

files) # VERSION
  files "$1"
  ;;

up) # PORT SECONDS: reads a model and runs it. Answers how many milliseconds nobody answered visitors
  cat >"$dir/next.json"
  redirect "$1" 0
  lost=$(mktemp)
  echo 1 >"$lost" # never 0: a gap can be shorter than what the loop sees
  (
    clock
    sum=0 good=$now bad=
    while :; do
      if answers "$1"; then
        clock
        [ -z "$bad" ] || { sum=$((sum + now - good)); echo $sum >"$lost"; bad=; }
        good=$now
      else
        bad=yes
      fi
      sleep 0.1
    done
  ) &
  watch=$!
  # shellcheck disable=SC2064
  trap "kill $watch 2>/dev/null; rm -f '$lost'" EXIT
  compose -p vps-app -f "$dir/next.json" up -d --no-build --remove-orphans >&2
  await "$1" "$2" vps-app "$dir/next.json"
  sleep 0.5 # for the one that watches
  cat "$lost"
  ;;

live) # KIND VERSION SLOT PORT: from here on, this is what runs
  [ "$1" != compose ] || [ ! -f "$dir/next.json" ] || mv "$dir/next.json" "$dir/live.json"
  echo "$1 $2 $3 $4" >"$dir/live.new"
  mv "$dir/live.new" "$dir/live"
  if [ "$1" = docker ]; then redirect "$4" "$3"; else redirect "$4" 0; fi
  ;;

back) # VERSION PORT SECONDS: runs the Compose app again that ran before
  files "$1"
  compose -p vps-app -f "$dir/live.json" up -d --no-build --remove-orphans >&2
  await "$2" "$3" vps-app "$dir/live.json"
  ;;

stop) # PROJECT SECONDS: ends the containers, but only after a moment for what visitors are loading. Volumes stay
  sleep "$2"
  compose -p "$1" down --timeout 20 --remove-orphans >&2
  ;;

tidy) # VERSION...: deletes what no version needs any more
  isKept() {
    wanted=$1
    shift
    for one in "$@"; do [ "$one" != "$wanted" ] || return 0; done
    return 1
  }
  for tag in $(docker image ls --format '{{.Tag}}' vps-app); do
    isKept "${tag%%-*}" "$@" || docker image rm "vps-app:$tag" >/dev/null 2>&1 || true
  done
  for file in "$dir"/versions/*.tar; do
    [ -f "$file" ] || continue
    name=${file##*/}
    isKept "${name%.tar}" "$@" || rm -f "$file"
  done
  rm -rf "$dir/build"
  docker image prune -f >/dev/null || true
  docker builder prune -f --filter until=72h >/dev/null || true
  ;;

output) # LINES: what the app writes
  [ -f "$dir/live" ] || exit 0
  read -r kind _ slot _ <"$dir/live"
  project=vps-app
  [ "$kind" != docker ] || project=vps-app-$slot
  docker compose -p "$project" logs --no-color --no-log-prefix --tail "$1"
  ;;

database) # KIND SECONDS: reads a model
  compose -p "vps-db-$1" -f - up -d --wait --wait-timeout "$2" >&2 || {
    compose -p "vps-db-$1" logs --no-color --no-log-prefix --tail 30 >&2 || true
    exit 98
  }
  ;;

drop) # KIND: with all its data
  compose -p "vps-db-$1" down --timeout 60 >&2
  docker volume rm -f "vps-db-$1" >/dev/null
  ;;

remove) # the app, but not its data: volumes and the folder where it ran stay
  if command -v docker >/dev/null; then
    for project in vps-app-1 vps-app-2 vps-app; do compose -p $project down --timeout 20 --remove-orphans >&2; done
    for tag in $(docker image ls --format '{{.Tag}}' vps-app); do docker image rm "vps-app:$tag" >/dev/null 2>&1 || true; done
    redirect 1 0
  fi
  if has_systemd && [ -f /etc/systemd/system/vps-app.service ]; then
    systemctl disable --quiet vps-app.service
    rm -f /etc/systemd/system/vps-app.service
    systemctl daemon-reload
  fi
  rm -rf "$dir/build" "$dir/versions" "$dir/live" "$dir/live.json" "$dir/next.json" "$dir/app.sh"
  ;;

*) fail 2 "There is no step $command" ;;
esac
