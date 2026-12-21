#!/usr/bin/env bash
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
engine="${CONTAINER_ENGINE:-docker}"
dex_image="${DEX_IMAGE:-$("${script_dir}/compose-image.sh" dex)}"
dex_config="${DEX_CONFIG:-$PWD/deploy/dev/dex-config.yaml}"
dex_name="${DEX_CONTAINER_NAME:-dex}"

"$engine" run --detach --name "$dex_name" \
  --publish 127.0.0.1:5556:5556 \
  --volume "${dex_config}:/etc/dex/config.yaml:ro" \
  "$dex_image" \
  dex serve /etc/dex/config.yaml

curl --fail --silent \
  --retry 30 --retry-all-errors --retry-delay 1 --retry-max-time 30 \
  --max-time 5 \
  http://127.0.0.1:5556/dex/healthz
