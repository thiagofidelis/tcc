#!/usr/bin/env bash

set -Eeuo pipefail

readonly SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
readonly PROJECT_ROOT="$(cd -- "${SCRIPT_DIR}/.." && pwd)"

SCENARIO="${1:-}"
RESET=false
SKIP_SEED=false
ACCOUNT_COUNT="${ACCOUNT_COUNT:-10000}"
PROJECTION_TIMEOUT_SECONDS="${PROJECTION_TIMEOUT_SECONDS:-120}"
MONITOR_PIDS=()
LOAD_TEST_EXIT_CODE=0

usage() {
  cat <<'EOF'
Uso:
  ./tests/run-benchmark.sh <relational|polyglot> [opções]

Opções:
  --reset       Remove todos os volumes TCC antes da campanha.
  --skip-seed   Não executa a preparação determinística das contas.
  --help        Exibe esta ajuda.

Variáveis opcionais:
  ACCOUNT_COUNT=10000
  PROJECTION_TIMEOUT_SECONDS=120

Exemplos:
  ./tests/run-benchmark.sh relational --reset
  ./tests/run-benchmark.sh polyglot --reset
  ./tests/run-benchmark.sh polyglot --skip-seed
EOF
}

if [[ "${SCENARIO}" == "--help" || "${SCENARIO}" == "-h" ]]; then
  usage
  exit 0
fi

if [[ "${SCENARIO}" != "relational" && "${SCENARIO}" != "polyglot" ]]; then
  usage
  exit 2
fi
shift

while (($# > 0)); do
  case "$1" in
    --reset)
      RESET=true
      ;;
    --skip-seed)
      SKIP_SEED=true
      ;;
    --help)
      usage
      exit 0
      ;;
    *)
      printf 'Opção desconhecida: %s\n\n' "$1" >&2
      usage >&2
      exit 2
      ;;
  esac
  shift
done

for command_name in docker mpstat iostat vmstat free; do
  if ! command -v "${command_name}" >/dev/null 2>&1; then
    printf 'Comando obrigatório não encontrado: %s\n' "${command_name}" >&2
    exit 1
  fi
done

if ! docker compose version >/dev/null 2>&1; then
  printf 'Docker Compose não está disponível.\n' >&2
  exit 1
fi

case "${SCENARIO}" in
  relational)
    WRITE_URL="http://localhost:${API_RELATIONAL_PORT:-8081}/transactions"
    READ_URL="http://localhost:${API_RELATIONAL_PORT:-8081}/accounts"
    ;;
  polyglot)
    WRITE_URL="http://localhost:${API_COMMAND_PORT:-8082}/transactions"
    READ_URL="http://localhost:${API_QUERY_PORT:-8083}/accounts"
    ;;
esac

readonly TIMESTAMP="$(date -u +'%Y%m%dT%H%M%SZ')"
readonly RESULT_DIR="${SCRIPT_DIR}/results/${TIMESTAMP}-${SCENARIO}"
mkdir -p "${RESULT_DIR}"
chmod 0777 "${RESULT_DIR}"

stop_monitors() {
  local pid

  for pid in "${MONITOR_PIDS[@]:-}"; do
    if kill -0 "${pid}" >/dev/null 2>&1; then
      kill "${pid}" >/dev/null 2>&1 || true
    fi
  done
  for pid in "${MONITOR_PIDS[@]:-}"; do
    wait "${pid}" >/dev/null 2>&1 || true
  done
}

trap stop_monitors EXIT INT TERM

cd "${PROJECT_ROOT}"

if [[ "${RESET}" == true ]]; then
  printf 'Removendo containers e volumes das campanhas anteriores...\n'
  docker compose --profile relational --profile polyglot down -v
else
  printf 'AVISO: executando sem reset. Para uma campanha comparável, use --reset.\n' >&2
fi

printf 'Subindo o cenário %s...\n' "${SCENARIO}"
docker compose --profile "${SCENARIO}" up -d --build --wait

if [[ "${SKIP_SEED}" == false ]]; then
  printf 'Preparando %s contas e aguardando a projeção de leitura...\n' "${ACCOUNT_COUNT}"
  docker run --rm --network host \
    -v "${SCRIPT_DIR}:/tests:ro" \
    -v "${RESULT_DIR}:/results" \
    -e "WRITE_URL=${WRITE_URL}" \
    -e "READ_URL=${READ_URL}" \
    -e "ACCOUNT_COUNT=${ACCOUNT_COUNT}" \
    -e "PROJECTION_TIMEOUT_SECONDS=${PROJECTION_TIMEOUT_SECONDS}" \
    grafana/k6 run \
    --summary-export=/results/seed-summary.json \
    /tests/seed.js | tee "${RESULT_DIR}/seed.log"
fi

free -h >"${RESULT_DIR}/memory-before.log"
docker compose --profile "${SCENARIO}" ps >"${RESULT_DIR}/compose-before.log"

mpstat -P ALL 1 >"${RESULT_DIR}/mpstat.log" &
MONITOR_PIDS+=("$!")

iostat -xz 1 >"${RESULT_DIR}/iostat.log" &
MONITOR_PIDS+=("$!")

vmstat 1 >"${RESULT_DIR}/vmstat.log" &
MONITOR_PIDS+=("$!")

(
  printf 'timestamp,name,cpu,mem_usage,mem_percent,net_io,block_io,pids\n'
  while true; do
    timestamp="$(date -u +'%Y-%m-%dT%H:%M:%SZ')"
    docker stats --no-stream \
      --format '{{.Name}},{{.CPUPerc}},{{.MemUsage}},{{.MemPerc}},{{.NetIO}},{{.BlockIO}},{{.PIDs}}' |
      while IFS= read -r metrics; do
        printf '%s,%s\n' "${timestamp}" "${metrics}"
      done
    sleep 1
  done
) >"${RESULT_DIR}/docker-stats.csv" &
MONITOR_PIDS+=("$!")

printf 'Monitoramento iniciado. Para acompanhar ao vivo em outro terminal: docker stats\n'
printf 'Resultados: %s\n' "${RESULT_DIR}"

set +e
docker run --rm --network host \
  -v "${SCRIPT_DIR}:/tests:ro" \
  -v "${RESULT_DIR}:/results" \
  -e "WRITE_URL=${WRITE_URL}" \
  -e "READ_URL=${READ_URL}" \
  -e "ACCOUNT_COUNT=${ACCOUNT_COUNT}" \
  grafana/k6 run \
  --summary-export=/results/load-summary.json \
  /tests/load-test.js | tee "${RESULT_DIR}/k6.log"
LOAD_TEST_EXIT_CODE=${PIPESTATUS[0]}
set -e

stop_monitors
MONITOR_PIDS=()

free -h >"${RESULT_DIR}/memory-after.log"
docker compose --profile "${SCENARIO}" ps >"${RESULT_DIR}/compose-after.log"

printf '\nCampanha concluída. Artefatos salvos em:\n%s\n' "${RESULT_DIR}"
printf 'Os containers permanecem ativos para inspeção manual.\n'
printf 'Para encerrá-los: docker compose --profile %s down\n' "${SCENARIO}"

if ((LOAD_TEST_EXIT_CODE != 0)); then
  printf 'K6 encerrou com código %d; consulte os thresholds no resumo.\n' "${LOAD_TEST_EXIT_CODE}" >&2
fi
exit "${LOAD_TEST_EXIT_CODE}"
