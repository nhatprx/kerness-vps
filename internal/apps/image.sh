#!/bin/sh
# One step of a build. It runs as root in a machine that is deleted afterwards, never on the VPS itself or in a project.
#
# Results go to stdout, and everything for the log to stderr. The exit codes from 80 on are in steps.go.
set -eu
export LC_ALL=C BUILDKIT_PROGRESS=plain BUILDX_NO_DEFAULT_ATTESTATIONS=1
umask 022
code=/build/code
command=$1
shift

fail() {
  echo "$2" >&2
  exit "$1"
}

# why tells a build that needed too much memory from one with a mistake.
why() {
  ! grep -q '^oom_kill [1-9]' /sys/fs/cgroup/memory.events 2>/dev/null || fail 80 "The build used up the memory that it can have"
  exit 1
}

# variables reads the list names, and NAME='VALUE' for each one. They come through a pipe, and go on as the environment of
# the programs, because everybody on the VPS can read arguments. This shell itself never has them: a variable of the app can
# have the same name as one of this script.
variables() {
  read -r names
  values=$(cat) more=
}

# with runs a program that gets the variables: with PROGRAM ARGUMENT...
with() (
  eval "$values
$more"
  exec "$@"
)

case $command in
code) # FOLDER: reads the code as a tar file
  mkdir -p "$code"
  tar -x --no-same-owner -f - -C "$code"
  [ -d "$code/$1" ] || fail 94 "The repository has no folder $1"
  ;;

railpack) # IMAGE FOLDER VERSION: reads the variables
  image=$1 version=$3
  cd "$code/$2"
  variables
  out=$(mktemp -d)
  # plan: a failure of the network gets another try
  plan() {
    set --
    for name in $names; do set -- "$@" --env "$name"; done
    tries=0
    until with railpack prepare . --plan-out "$out/railpack-plan.json" --info-out "$out/info.json" "$@" >"$out/log" 2>&1; do
      [ $? = 75 ] && [ $tries -lt 3 ] || { cat "$out/log" >&2; fail 81 "Railpack does not know how to build this"; }
      tries=$((tries + 1))
      sleep 5
    done
  }
  plan
  if [ -n "$version" ]; then
    # Each language has a variable of its own for that, and only now it is known which one.
    language=$(jq -r '.detectedProviders[0] // ""' "$out/info.json" | tr '[:lower:]' '[:upper:]')
    case $language in
      JAVA) language=JDK ;;
      GOLANG) language=GO ;;
      NODE) [ "$(jq -r '.metadata.nodeRuntime // ""' "$out/info.json")" != bun ] || language=BUN ;;
    esac
    if [ "$language" = PHP ]; then
      more="export RAILPACK_PACKAGES=\"\${RAILPACK_PACKAGES:-} php@$version\""
      names="$names RAILPACK_PACKAGES"
    else
      more="export RAILPACK_${language}_VERSION=$version"
      names="$names RAILPACK_${language}_VERSION"
    fi
    plan
  fi
  cat "$out/log" >&2
  set --
  for name in $names; do set -- "$@" --secret "id=$name,env=$name"; done
  # The values are not part of what BuildKit compares, so it has to know when they change.
  sum=$(for name in $names; do with printenv "$name"; done | sha256sum | cut -d' ' -f1)
  with docker buildx build --load -t "$image" -f "$out/railpack-plan.json" --build-arg "BUILDKIT_SYNTAX=$(cat /etc/railpack-frontend)" \
    --build-arg "secrets-hash=$sum" "$@" . >&2 || why
  ;;

docker) # IMAGE FOLDER: reads the variables, of which a Dockerfile gets those that it asks for with ARG
  image=$1
  cd "$code/$2"
  variables
  asked=" $(sed -nE 's/^[[:space:]]*[Aa][Rr][Gg][[:space:]]+(.*)$/\1/p' Dockerfile | tr '[:space:]' '\n' | sed 's/=.*//' | tr '\n' ' ') "
  set --
  for name in $names; do case $asked in *" $name "*) set -- "$@" --build-arg "$name" ;; esac; done
  with docker buildx build --load -t "$image" "$@" . >&2 || why
  ;;

model) # FOLDER: as in app.sh
  cd "$code/$1"
  for file in compose.yaml compose.yml docker-compose.yaml docker-compose.yml; do [ ! -f $file ] || break; done
  env=$(mktemp)
  cat >"$env"
  set -- --env-file "$env"
  [ ! -f .env ] || set -- --env-file .env "$@"
  docker compose -p vps-app --project-directory . "$@" -f "$file" config --format json
  ;;

compose) # reads a model, and builds its images
  cat >"$code/../model.json"
  docker compose --progress plain -p vps-app -f "$code/../model.json" build >&2 || why
  ;;

save) # IMAGE...: as a tar file
  docker save "$@"
  ;;

tidy) # GIGABYTES: what the cache of the project can keep
  docker image prune -a -f >/dev/null
  docker builder prune -f --keep-storage "$1gb" >/dev/null
  ;;

*) fail 2 "There is no step $command" ;;
esac
