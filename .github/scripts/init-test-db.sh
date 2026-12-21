#!/usr/bin/env bash
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
engine="${CONTAINER_ENGINE:-docker}"
postgres_image="${POSTGRES_IMAGE:-$("${script_dir}/compose-image.sh" postgres)}"
init_sql="${INIT_SQL:-$PWD/deploy/dev/postgres-init.sql}"

"$engine" run --rm --network host \
  --volume "${init_sql}:/init.sql:ro" \
  "$postgres_image" \
  psql -v ON_ERROR_STOP=1 -h 127.0.0.1 -U postgres -d flight_briefing -f /init.sql
