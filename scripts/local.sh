#!/usr/bin/env bash
# Run all of Harbour on this machine, without NPM or GHCR: the control plane,
# router, registry and three agents that act as three servers.
set -euo pipefail
cd "$(dirname "$0")/.."

ENV_FILE=stacks/stack.env
STACKS=(control-plane router registry agent agent-2 agent-3)
PREFIX=harbour

usage() {
  cat <<'EOF'
Usage: scripts/local.sh <command>

  up       Build the images, start everything, then run the checks
  login    Set up or change the login provider (any OpenID Connect provider)
  check    Check a running copy
  logs     Follow the logs (add a stack name to see only that one)
  down     Stop everything and keep the data
  reset    Stop everything and delete the local database, registry and apps
EOF
}

die() { echo "error: $*" >&2; exit 1; }

setting() { sed -n "s/^$1=//p" "$ENV_FILE" | tail -1 | sed "s/^'\(.*\)'$/\1/"; }

stack() {
  local name=$1 file=${1%%-[23]}; shift
  local files=(-f "stacks/$file.yml")
  [[ -e scripts/local/$file.yml ]] && files+=(-f "scripts/local/$file.yml")
  if [[ $file == agent ]]; then
    local number=${name#agent}; number=${number#-}
    HARBOUR_NODE_TOKEN=$(setting HARBOUR_BOOTSTRAP_NODES | tr ',' '\n' | sed -n "s/^server-${number:-1}=//p")
    NODE_PRIVATE_IP=$(docker network inspect bridge -f '{{(index .IPAM.Config 0).Gateway}}')
    export HARBOUR_NODE_TOKEN NODE_PRIVATE_IP
  fi
  docker compose --env-file "$ENV_FILE" -p "$PREFIX-$name" "${files[@]}" "$@"
}

put() { # replace or add one setting
  local tmp
  [[ $2 != *"'"* ]] || die "$1 must not contain a single quote"
  tmp=$(mktemp "$ENV_FILE.XXXX")
  { grep -v "^$1=" "$ENV_FILE" || true; printf "%s='%s'\n" "$1" "$2"; } > "$tmp"
  mv "$tmp" "$ENV_FILE"
}

# Adds whatever is missing and never changes a value: a new password would
# lock out the existing database.
write_env() {
  [[ -e $ENV_FILE ]] || { (umask 077; : > "$ENV_FILE"); echo "Created $ENV_FILE"; }
  add() { grep -q "^$1=" "$ENV_FILE" || put "$1" "$2"; }
  add HARBOUR_DASHBOARD_HOST harbour.localhost
  [[ $(setting HARBOUR_DASHBOARD_HOST) == harbour.localhost ]] || return 0 # guard explains
  add HARBOUR_VERSION dev
  add HARBOUR_APPS_DOMAIN localhost
  add POSTGRES_PASSWORD "$(openssl rand -hex 24)"
  add HARBOUR_MASTER_KEY "$(openssl rand -base64 32)"
  add HARBOUR_ROUTER_TOKEN "$(openssl rand -hex 32)"
  add ROUTER_BIND_ADDR 127.0.0.1
  add ROUTER_PORT 8088
  add NPM_CIDR 172.16.0.0/12
  add REGISTRY_USERNAME harbour
  add REGISTRY_PASSWORD "$(openssl rand -hex 12)"
  add REGISTRY_HTTP_SECRET "$(openssl rand -hex 32)"
  add HARBOUR_BOOTSTRAP_NODES "server-1=$(openssl rand -hex 32),server-2=$(openssl rand -hex 32),server-3=$(openssl rand -hex 32)"
  add HARBOUR_CONTROL_URL http://harbour-control:8080
  add HARBOUR_SIGNUP open
  add HARBOUR_BOOTSTRAP_ADMIN first
  # These follow from the values above.
  put HARBOUR_PUBLIC_URL "http://harbour.localhost:$(setting ROUTER_PORT)"
  # Docker allows a registry without TLS at this address only.
  put REGISTRY_HOST 127.0.0.1
  put HARBOUR_REGISTRY "127.0.0.1:$(setting ROUTER_PORT)"
  put HARBOUR_REGISTRY_URL http://harbour-registry:5000
  put HARBOUR_REGISTRY_USERNAME "$(setting REGISTRY_USERNAME)"
  put HARBOUR_REGISTRY_PASSWORD "$(setting REGISTRY_PASSWORD)"
}

# The stacks use fixed volume names, so never touch a real installation.
guard() {
  [[ -e $ENV_FILE ]] || die "$ENV_FILE does not exist; run '$0 up' first"
  [[ $(setting HARBOUR_DASHBOARD_HOST) == harbour.localhost ]] ||
    die "$ENV_FILE is not a local test configuration"
  local volume owner
  for volume in harbour-db harbour-data harbour-router harbour-registry; do
    owner=$(docker volume inspect -f '{{index .Labels "com.docker.compose.project"}}' "$volume" 2>/dev/null) || continue
    case $owner in
      "$PREFIX-control-plane" | "$PREFIX-router" | "$PREFIX-registry") ;;
      *) die "volume $volume belongs to another installation (${owner:-unknown})" ;;
    esac
  done
}

login() {
  [[ -t 0 ]] || die "no login provider is set up; run '$0 login' in a terminal"
  cat <<EOF

Harbour signs you in through your own OpenID Connect provider.
In the provider, create a confidential (web) client with this redirect URL:

  $(setting HARBOUR_PUBLIC_URL)/auth/callback/oidc

EOF
  local issuer id secret name
  read -rp "Issuer URL: " issuer
  read -rp "Client ID: " id
  read -rsp "Client secret (hidden): " secret; echo
  read -rp "Name on the sign-in button [my account]: " name
  [[ -n $issuer && -n $id && -n $secret ]] || die "issuer, client ID and secret are all needed"
  curl -fsS -m 10 "${issuer%/}/.well-known/openid-configuration" >/dev/null ||
    die "no OpenID Connect provider answers at $issuer"
  put HARBOUR_AUTH_PROVIDERS oidc
  put HARBOUR_AUTH_OIDC_TYPE oidc
  put HARBOUR_AUTH_OIDC_ISSUER "$issuer"
  put HARBOUR_AUTH_OIDC_CLIENT_ID "$id"
  put HARBOUR_AUTH_OIDC_CLIENT_SECRET "$secret"
  put HARBOUR_AUTH_OIDC_NAME "${name:-my account}"
}

build() {
  local c pids=() failed=0
  echo "Building images (the first run takes longer)..."
  for c in control router agent; do
    docker build -q -f "docker/$c.Dockerfile" -t "ghcr.io/hhhug000/harbour-$c:$(setting HARBOUR_VERSION)" . >/dev/null &
    pids+=($!)
  done
  for c in "${pids[@]}"; do wait "$c" || failed=1; done
  ((failed == 0)) || die "an image did not build"
}

start() {
  local name
  echo "Starting..."
  # --wait would treat the registry's one-shot password container as a failure.
  for name in "${STACKS[@]}"; do
    local wait=(--wait --wait-timeout 60)
    [[ $name == registry ]] && wait=()
    stack "$name" --progress quiet up -d "${wait[@]}" || {
      stack "$name" logs --tail 30 >&2
      die "$name did not start"
    }
  done
  containers start
}

# Containers of deployed apps belong to the agents, not to a stack.
containers() {
  local id ids
  for id in $(stack control-plane exec -T harbour-db psql -U harbour -Atc 'SELECT id FROM nodes' 2>/dev/null); do
    ids=$(docker ps -aq --filter "label=harbour.managed" --filter "label=harbour.node=$id")
    # shellcheck disable=SC2086
    [[ -z $ids ]] || docker "$@" $ids >/dev/null
  done
}

app_networks() {
  local id
  for id in $(stack control-plane exec -T harbour-db psql -U harbour -Atc 'SELECT id FROM apps' 2>/dev/null); do
    docker network rm "harbour-app-$id" >/dev/null 2>&1 || true
  done
}

FAILED=0
report() { # description, "ok" or a problem
  if [[ $2 == ok ]]; then echo "  ok    $1"; else echo "  FAIL  $1: $2"; FAILED=1; fi
}
expect() { # description, wanted status, curl arguments
  local what=$1 want=$2 got; shift 2
  got=$(curl -s -o /dev/null -m 5 --retry 5 --retry-delay 1 --retry-connrefused -w '%{http_code}' "$@") || true
  [[ $got == "$want" ]] && got=ok || got="got $got, want $want"
  report "$what" "$got"
}

check() {
  local port url name online location
  port=$(setting ROUTER_PORT); url=http://127.0.0.1:$port
  echo "Checking..."
  expect "dashboard loads"               200 -H "Host: harbour.localhost" "$url/"
  expect "API reaches the database"      200 -H "Host: harbour.localhost" "$url/api/status"
  expect "registry accepts its password" 200 \
    -u "$(setting REGISTRY_USERNAME):$(setting REGISTRY_PASSWORD)" "$url/v2/"
  expect "registry refuses strangers"    401 "$url/v2/"
  for _ in $(seq 20); do
    online=$(stack control-plane exec -T harbour-db psql -U harbour -Atc \
      "SELECT count(*) FROM nodes WHERE last_seen_at > now() - interval '45 seconds'" 2>/dev/null) || online=0
    [[ $online == 3 ]] && break
    sleep 0.5
  done
  [[ $online == 3 ]] && online=ok || online="${online:-0} of 3 connected"
  report "three servers are online" "$online"
  location=$(curl -s -o /dev/null -m 15 -w '%{redirect_url}' -H "Host: harbour.localhost" "$url/auth/login/oidc") || true
  case $location in
    '' | *'/?error='*) report "login provider answers" "Harbour cannot use $(setting HARBOUR_AUTH_OIDC_ISSUER); see '$0 logs control-plane'" ;;
    *) report "login provider answers" ok ;;
  esac
  ((FAILED == 0)) || die "some checks failed"
  echo
  echo "Open http://harbour.localhost:$port"
}

stop() {
  local i
  for ((i = ${#STACKS[@]} - 1; i >= 0; i--)); do stack "${STACKS[i]}" --progress quiet down "$@"; done
}

case ${1:-} in
  up)
    write_env; guard
    [[ -n $(setting HARBOUR_AUTH_PROVIDERS) ]] || login
    build; start; check
    ;;
  login)
    write_env; guard; login
    echo "Saved. Run '$0 up' to use it."
    ;;
  check) guard; check ;;
  logs)
    guard
    if [[ -n ${2:-} ]]; then
      [[ " ${STACKS[*]} " == *" $2 "* ]] || die "unknown stack '$2' (${STACKS[*]})"
      stack "$2" logs -f --tail 50
    else
      trap 'trap - INT TERM; kill 0' INT TERM # stop every follower with us
      for name in "${STACKS[@]}"; do stack "$name" logs -f --tail 20 & done
      wait
    fi
    ;;
  down) guard; containers stop; stop; echo "Stopped. Data kept." ;;
  reset)
    guard
    read -rp "Delete the local database, registry and all locally deployed apps? [y/N] " answer
    [[ $answer == [yY] ]] || die "nothing was deleted"
    containers rm -fv; app_networks; stop -v
    echo "Stopped. Local data deleted."
    ;;
  *) usage; [[ ${1:-} =~ ^(|help|-h|--help)$ ]] || exit 1 ;;
esac
