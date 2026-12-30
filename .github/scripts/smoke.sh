#!/usr/bin/env bash
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
image="${1:-flight-briefing-backend:local}"
engine="${CONTAINER_ENGINE:-docker}"
postgres_image="${POSTGRES_IMAGE:-$("${script_dir}/compose-image.sh" postgres)}"
network_name="${SMOKE_NETWORK:-smoke}"
pg_name="${SMOKE_PG_NAME:-smoke-pg}"
backend_name="${SMOKE_BACKEND_NAME:-backend}"
api_port="${SMOKE_API_PORT:-8080}"
internal_port="${SMOKE_INTERNAL_PORT:-9090}"

cleanup() {
  local exit_code=$?
  if [[ "$exit_code" -ne 0 ]]; then
    "$engine" logs "$backend_name" || true
    "$engine" logs "$pg_name" || true
  fi
  "$engine" rm --force "$backend_name" "$pg_name" >/dev/null 2>&1 || true
  "$engine" network rm "$network_name" >/dev/null 2>&1 || true
}
trap cleanup EXIT

"$engine" network create "$network_name"
"$engine" run --detach --name "$pg_name" --network "$network_name" \
  --env POSTGRES_DB=flight_briefing \
  --env POSTGRES_HOST_AUTH_METHOD=trust \
  --volume "$PWD/deploy/dev/postgres-init.sql:/docker-entrypoint-initdb.d/01-init.sql:ro" \
  "$postgres_image"

for _ in {1..30}; do
  if "$engine" exec "$pg_name" pg_isready -h 127.0.0.1 -U postgres -d flight_briefing; then
    break
  fi
  sleep 1
done
"$engine" exec "$pg_name" pg_isready -h 127.0.0.1 -U postgres -d flight_briefing

"$engine" run --rm --network "$network_name" --read-only --cap-drop all \
  --env DB_OWNER_URL="postgres://flight_briefing_owner@${pg_name}:5432/flight_briefing?sslmode=disable" \
  "$image" migrate

"$engine" run --detach --name "$backend_name" --network "$network_name" \
  --publish "127.0.0.1:${api_port}:8080" --publish "127.0.0.1:${internal_port}:9090" \
  --read-only --cap-drop all \
  --env DB_APP_URL="postgres://flight_briefing_app@${pg_name}:5432/flight_briefing?sslmode=disable" \
  --env OIDC_ISSUER_URL="http://127.0.0.1:1/unreachable" \
  --env OIDC_CLIENT_ID="smoke-client" \
  --env OIDC_REDIRECT_URL="http://127.0.0.1:${api_port}/api/auth/callback" \
  "$image" serve

curl --fail --silent --retry 30 --retry-all-errors --retry-delay 1 --retry-max-time 30 --max-time 5 "http://127.0.0.1:${api_port}/api/health"
me_status="$(curl --silent --output /dev/null --write-out '%{http_code}' --max-time 5 "http://127.0.0.1:${api_port}/api/me")"
test "$me_status" = "401"
curl --fail --silent --max-time 5 "http://127.0.0.1:${internal_port}/healthz"
curl --fail --silent --max-time 5 "http://127.0.0.1:${internal_port}/readyz"
status_before="$(curl --fail --silent --max-time 5 "http://127.0.0.1:${internal_port}/status")"
grep -q '"status":"missing"' <<< "$status_before"

"$engine" run --rm --network "$network_name" --read-only --cap-drop all \
  --env DB_OWNER_URL="postgres://flight_briefing_owner@${pg_name}:5432/flight_briefing?sslmode=disable" \
  --volume "$PWD/deploy/dev/seed-fixture.yaml:/seed-fixture.yaml:ro" \
  "$image" seed --file /seed-fixture.yaml

status_after="$(curl --fail --silent --max-time 5 "http://127.0.0.1:${internal_port}/status")"
grep -q '"edition":"261225-dev-r2"' <<< "$status_after"
metrics_body="$(curl --fail --silent --max-time 5 "http://127.0.0.1:${internal_port}/metrics")"
grep -q 'http_requests_total' <<< "$metrics_body"
