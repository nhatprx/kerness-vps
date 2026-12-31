#!/bin/sh
# Deploys the repository of the current folder at GitHub to a Kerness VPS, and shows the log.
# It needs sh, git, curl and awk. The key comes from the environment and goes to curl through a pipe, because everybody on
# a computer can read the arguments of programs.
set -eu

usage() {
  cat <<'END'
Usage: kerness-deploy.sh INSTANCE [options]
       kerness-deploy.sh api METHOD PATH [JSON, or @FILE]

Environment:
  KERNESS_URL        address of the dashboard, such as https://dev.example.com
  KERNESS_KEY        a key from its page "Keys for agents"

Options:
  --port PORT        where the app answers (3000)
  --branch BRANCH    (the current one)
  --folder FOLDER    with the code of the app (.)
  --kind KIND        auto, railpack, docker or compose (auto)
  --private          the repository is private, and the VPS gets a deploy key for it
  --via-github       it is private, and its person has connected GitHub in the dashboard
  --no-follow        do not deploy each push by itself

For an instance that does not exist yet:
  --cpu CORES (1)  --memory GB (2)  --disk GB (10)  --image IMAGE (ubuntu/26.04)

Ends with 0 when the new version runs, 1 when something failed, 2 for wrong use, and 3 when the person has to do something.
END
}

say() { printf '%s\n' "$*" >&2; }
wrong() { say "$*"; exit 2; }
fail() { say "$*"; exit 1; }

# call METHOD PATH [CURL OPTIONS]: the answer is in $answer and the status in $status, 000 without a connection.
call() {
  method=$1 address=$KERNESS_URL$2
  shift 2
  status=$(printf 'header = "Authorization: Bearer %s"\n' "$KERNESS_KEY" |
    curl -sS --config - --proto '=http,https' --connect-timeout 20 -o "$answer" -w '%{http_code}' -X "$method" "$@" "$address") || status=000
}
send() { # METHOD PATH JSON
  call "$1" "$2" -H 'Content-Type: application/json' --data-binary "$3"
}
isOK() { case $status in 2??) return 0 ;; esac; return 1; }
reason() {
  text=$(sed -e 's/\\"/'"'"'/g' -n -e 's/.*"error":"\([^"]*\)".*/\1/p' "$answer" 2>/dev/null) || text=
  printf '%s' "${text:-The server answered with status $status}"
}
must() { isOK || fail "$1: $(reason)"; }

# records prints the answer with every object on a line of its own, without its brace. Quotes in texts are escaped, so
# "state":"ready" can only be a field.
records() { awk 'BEGIN { RS = "{" } { gsub(/\n/, ""); print }' "$answer"; }
# app reads the app into $repository, $newest, $problem and $key.
app() {
  call GET "/api/projects/$name/app"
  isOK || return 1
  repository=$(records | sed -n 's/^"repository":"\([^"]*\)","branch".*/\1/p' | sed -n 1p)
  newest=$(records | sed -n 's/^"number":\([0-9]*\),"version".*/\1/p' | sed -n 1p)
  newest=${newest:-0}
  problem=$(tr -d '\n' <"$answer" | sed -n -e 's/\\"/'"'"'/g' -e 's/"deployments":.*//' -e 's/.*"error":"\([^"]*\)".*/\1/p')
  key=$(tr -d '\n' <"$answer" | sed -n -e 's/"deployments":.*//' -e 's/.*"key":"\([^"]*\)".*/\1/p')
}
stateOf() { records | sed -n 's/^"number":'"$1"',"version":[0-9]*,"state":"\([a-z]*\)".*/\1/p' | sed -n 1p; }

instance() { # its state, or nothing
  call GET /api/projects
  must "Could not list the instances"
  state=$(records | sed -n 's/^"name":"'"$name"'","state":"\([a-z]*\)".*/\1/p' | sed -n 1p)
}

waitForInstance() {
  tries=0
  while [ "$state" != running ]; do
    tries=$((tries + 1))
    [ $tries -le 100 ] || fail "The instance $name does not run. Its state is ${state:-unknown}"
    sleep "$pause"
    instance
  done
}

askForKey() {
  say "The person has to let the VPS read this repository. Ask them to open"
  say "  https://github.com/$source/settings/keys/new"
  say "and to add this deploy key, without write access. Then run this again:"
  say "  $key"
  exit 3
}

[ $# -gt 0 ] || { usage >&2; exit 2; }
case $1 in -h | --help) usage; exit 0 ;; esac

: "${KERNESS_URL:=}" "${KERNESS_KEY:=}"
KERNESS_URL=${KERNESS_URL%/}
case $KERNESS_URL in
  *[!A-Za-z0-9:/.-]*) wrong "KERNESS_URL is not an address" ;; # least of all one with an @, which leads somewhere else
  https://?* | http://localhost:[0-9]* | http://10.213.77.1) ;;
  '') wrong "Set KERNESS_URL to the address of the dashboard" ;;
  *) wrong "KERNESS_URL has to begin with https://. Only http://localhost and the address in the tunnel go without" ;;
esac
case $KERNESS_KEY in
  '') say "KERNESS_KEY is not set. Ask the person to set it to a key from the page \"Keys for agents\" of the dashboard"; exit 3 ;;
  *[!A-Za-z0-9_]*) wrong "KERNESS_KEY is not a key" ;;
esac
folder=$(mktemp -d)
answer=$folder/answer
trap 'rm -rf "$folder"' EXIT
trap 'exit 130' INT TERM
pause=${KERNESS_PAUSE:-3} # the tests are faster

if [ "$1" = api ]; then
  [ $# -eq 3 ] || [ $# -eq 4 ] || wrong "Usage: kerness-deploy.sh api METHOD PATH [JSON, or @FILE]"
  case $3 in /*) ;; *) wrong "A path begins with /" ;; esac
  if [ $# -eq 4 ]; then send "$2" "$3" "$4"; else call "$2" "$3"; fi
  [ ! -f "$answer" ] || cat "$answer"
  isOK || fail "Status $status"
  exit 0
fi

name=$1
shift
port=3000 branch='' in=. kind=auto private=false via="" follow=true cpu=1 memory=2 disk=10 image=ubuntu/26.04
while [ $# -gt 0 ]; do
  case $1 in
    --private) private=true; shift; continue ;;
    --via-github) via=github; shift; continue ;;
    --no-follow) follow=false; shift; continue ;;
    -h | --help) usage; exit 0 ;;
  esac
  [ $# -gt 1 ] || wrong "$1 needs a value, or does not exist"
  case $1 in
    --port) port=$2 ;; --branch) branch=$2 ;; --folder) in=$2 ;; --kind) kind=$2 ;;
    --cpu) cpu=$2 ;; --memory) memory=$2 ;; --disk) disk=$2 ;; --image) image=$2 ;;
    *) wrong "There is no option $1" ;;
  esac
  shift 2
done
case $name in '' | *[!a-z0-9-]*) wrong "The name of an instance has lowercase letters, digits and hyphens" ;; esac
for number in "$port" "$cpu" "$memory" "$disk"; do
  case $number in '' | *[!0-9]*) wrong "$number is not a number" ;; esac
done

remote=$(git remote get-url origin 2>/dev/null) || wrong "This folder has no repository with a remote named origin"
case $remote in
  https://github.com/* | git@github.com:* | ssh://git@github.com/*) source=${remote#*github.com?} ;;
  https://*@github.com/*) source=${remote#*@github.com/} ;; # with a name or a token
  *) source='' ;;
esac
source=${source%/}
source=${source%.git}
case $source in ?*/?*) ;; *) wrong "The remote origin is not a repository at GitHub" ;; esac
[ -n "$branch" ] || branch=$(git symbolic-ref --short HEAD 2>/dev/null) || wrong "No branch is checked out. Name one with --branch"
# These go into JSON as they are.
case $source$branch$in$kind$image in *[!A-Za-z0-9/._-]*) wrong "The repository, branch, folder, kind and image can have letters, digits and / . _ - here" ;; esac
if [ -n "$(git log -1 --format=%H "origin/$branch..$branch" 2>/dev/null)" ]; then
  say "Note: some commits of $branch are not pushed yet. Only those at GitHub are deployed."
fi

instance
if [ -z "$state" ]; then
  say "Making the instance $name. This can take some minutes."
  send POST /api/projects '{"name":"'"$name"'","image":"'"$image"'","limits":{"cpu":'"$cpu"',"memoryGB":'"$memory"',"diskGB":'"$disk"'}}'
  case $status in
    000 | 504 | 524) state=unknown ;; # something in between has lost patience, and the VPS goes on
    *) must "Could not make the instance"; instance ;;
  esac
elif [ "$state" = stopped ]; then
  say "Starting the instance $name."
  send POST "/api/projects/$name/state" '{"verb":"start"}'
  must "Could not start the instance"
  instance
fi
waitForInstance

app || fail "Could not read the app: $(reason)"
before=$newest
if [ -z "$repository" ]; then
  say "Connecting $source, branch $branch."
  send PUT "/api/projects/$name/app" '{"repository":"'"$source"'","branch":"'"$branch"'","private":'"$private"',"folder":"'"$in"'","kind":"'"$kind"'","port":'"$port"',"follow":'"$follow"',"via":"'"$via"'"}'
  must "Could not connect the repository. If it is private, use --via-github or --private"
  app || fail "Could not read the app: $(reason)"
  [ -z "$key" ] || askForKey
elif [ "$(printf %s "$repository" | tr '[:upper:]' '[:lower:]')" = "$(printf %s "$source" | tr '[:upper:]' '[:lower:]')" ]; then
  say "Deploying the newest commit of $source. The branch and the port stay as they are in the dashboard."
  call POST "/api/projects/$name/app/deploy"
  if ! isOK; then
    why=$(reason)
    [ -z "$key" ] || case $why in *GitHub*) say "$why"; askForKey ;; esac
    fail "Could not deploy: $why"
  fi
  before=0 # it is queued already, or was before
else
  fail "The instance $name runs $repository. Choose another name, or ask the person to connect $source"
fi

number=0 shown=0 lost=0 tries=0
while :; do
  if app; then
    lost=0
    [ "$number" -ne 0 ] || [ "$newest" -le "$before" ] || number=$newest
  else
    # An update of the dashboard, or the network. The VPS goes on meanwhile.
    lost=$((lost + 1))
    case $status in 401 | 403) lost=100 ;; esac
    [ $lost -le 40 ] || fail "Could not read the app: $(reason)"
    sleep "$pause"
    continue
  fi
  if [ "$number" -eq 0 ]; then
    tries=$((tries + 1))
    [ $tries -le 40 ] || fail "No deployment has started. ${problem:-Look at the instance in the dashboard}"
    sleep "$pause"
    continue
  fi
  state=$(stateOf "$number")
  call GET "/api/projects/$name/app/log?deployment=$number" -H 'Accept: text/plain'
  if isOK; then
    size=$(wc -c <"$answer" | tr -d ' ')
    if [ "$size" -gt "$shown" ]; then
      tail -c "+$((shown + 1))" "$answer"
      shown=$size
    fi
  fi
  case $state in
    ready)
      say "Deployment $number of $name runs. If it is not public yet, ask the person to press Publish, with the port of the app."
      exit 0 ;;
    failed) fail "Deployment $number of $name failed. The reason is at the end of the log above." ;;
    '') fail "Deployment $number is not in the list any more. Look at the instance in the dashboard" ;;
  esac
  sleep "$pause"
done
