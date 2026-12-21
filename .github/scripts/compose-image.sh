#!/usr/bin/env bash
set -euo pipefail

service="${1:?service name is required}"
script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
compose_file="${2:-${script_dir}/../../compose.yaml}"

if [[ ! -f "$compose_file" ]]; then
  echo "compose file not found: ${compose_file}" >&2
  exit 1
fi

image="$(
  awk -v svc="$service" '
    /^services:/ { in_services = 1; next }
    in_services && /^[^[:space:]]/ { in_services = 0; in_service = 0 }
    in_services && $0 ~ "^  " svc ":[[:space:]]*$" { in_service = 1; next }
    in_service && /^  [^[:space:]]/ { in_service = 0 }
    in_service && /^[[:space:]]+image:[[:space:]]+/ {
      sub(/^[[:space:]]+image:[[:space:]]+/, "")
      sub(/[[:space:]]*(#.*)?$/, "")
      gsub(/^"|"$|^\047|\047$/, "")
      print
      exit
    }
  ' "$compose_file"
)"

if [[ -z "$image" ]]; then
  echo "failed to resolve image for service '${service}' from ${compose_file}" >&2
  exit 1
fi

printf '%s\n' "$image"
