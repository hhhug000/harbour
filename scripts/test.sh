#!/usr/bin/env bash
# Run every test. Needs Go, git and Docker; add "quick" to skip the end-to-end
# tests, which build and run real containers.
set -euo pipefail
cd "$(dirname "$0")/.."

id=harbour-test-$$
cleanup() { docker rm -fv "$id-db" "$id-registry" >/dev/null 2>&1 || true; }
trap cleanup EXIT

docker run -d --name "$id-db" -e POSTGRES_PASSWORD=test -p 127.0.0.1::5432 postgres:17-alpine -c fsync=off -c max_connections=300 >/dev/null
port() { docker port "$1" "$2" | head -1 | sed 's/.*://'; }
for _ in $(seq 60); do
  docker exec "$id-db" pg_isready -q -h 127.0.0.1 -U postgres && break
  sleep 0.5
done
HARBOUR_TEST_DATABASE_URL=postgres://postgres:test@127.0.0.1:$(port "$id-db" 5432)/postgres
export HARBOUR_TEST_DATABASE_URL

go vet ./...
if [[ ${1:-} == quick ]]; then
  go test -race -count=1 ./...
  exit
fi
docker run -d --name "$id-registry" -e REGISTRY_STORAGE_DELETE_ENABLED=true -p 127.0.0.1::5000 registry:2 >/dev/null
HARBOUR_TEST_REGISTRY=127.0.0.1:$(port "$id-registry" 5000)
export HARBOUR_TEST_REGISTRY
go vet -tags e2e ./test/e2e
go test -race -count=1 ./... &
unit=$!
# Each of these runs a small Harbour; more at once and builds run out of time.
go test -race -count=1 -tags e2e -parallel 4 -timeout 15m "${@}" ./test/e2e
wait "$unit"
