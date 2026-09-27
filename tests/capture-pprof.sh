#!/usr/bin/env bash

set -Eeuo pipefail

readonly SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"

SCENARIO="${1:-}"
PROFILE_SECONDS="${PROFILE_SECONDS:-30}"

if [[ "${SCENARIO}" != "relational" && "${SCENARIO}" != "polyglot" ]]; then
  printf 'Uso: PROFILE_SECONDS=30 ./tests/capture-pprof.sh <relational|polyglot>\n' >&2
  exit 2
fi
if ! [[ "${PROFILE_SECONDS}" =~ ^[1-9][0-9]*$ ]]; then
  printf 'PROFILE_SECONDS deve ser um inteiro positivo.\n' >&2
  exit 2
fi

timestamp="$(date -u +'%Y%m%dT%H%M%SZ')"
output_dir="${SCRIPT_DIR}/profiles/${timestamp}-${SCENARIO}"
mkdir -p "${output_dir}"

names=()
urls=()
if [[ "${SCENARIO}" == "relational" ]]; then
  names+=(api-relational)
  urls+=("http://127.0.0.1:${API_RELATIONAL_PORT:-8081}")
else
  names+=(api-command api-query worker)
  urls+=(
    "http://127.0.0.1:${API_COMMAND_PORT:-8082}"
    "http://127.0.0.1:${API_QUERY_PORT:-8083}"
    "http://127.0.0.1:${WORKER_HEALTH_PORT:-8084}"
  )
fi

pids=()
for index in "${!names[@]}"; do
  curl --fail --silent --show-error \
    --max-time "$((PROFILE_SECONDS + 10))" \
    "${urls[$index]}/debug/pprof/profile?seconds=${PROFILE_SECONDS}" \
    --output "${output_dir}/${names[$index]}-cpu.pb.gz" &
  pids+=("$!")
done

exit_code=0
for pid in "${pids[@]}"; do
  if ! wait "${pid}"; then
    exit_code=1
  fi
done

for index in "${!names[@]}"; do
  if ! curl --fail --silent --show-error \
    "${urls[$index]}/debug/pprof/heap" \
    --output "${output_dir}/${names[$index]}-heap.pb.gz"; then
    exit_code=1
  fi
done

printf 'Perfis salvos em %s\n' "${output_dir}"
printf 'Analise com: go tool pprof -http=:0 <arquivo.pb.gz>\n'
exit "${exit_code}"
