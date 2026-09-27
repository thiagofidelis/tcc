#!/usr/bin/env bash

set -Eeuo pipefail

readonly SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
readonly PROJECT_ROOT="$(cd -- "${SCRIPT_DIR}/.." && pwd)"

SCENARIO="${1:-}"
shift || true

ACCOUNT_COUNT="${ACCOUNT_COUNT:-10000}"
TRANSACTIONS_PER_ACCOUNT="${TRANSACTIONS_PER_ACCOUNT:-100}"
RESOURCE_PROFILE="${RESOURCE_PROFILE:-component}"
RATES="${RATES:-250,500,1000,1500,2000}"
WARMUP_DURATION="${WARMUP_DURATION:-30s}"
TEST_DURATION="${TEST_DURATION:-2m}"
PROJECTION_TIMEOUT_MS="${PROJECTION_TIMEOUT_MS:-5000}"
CONSISTENCY_TIMEOUT_SECONDS="${CONSISTENCY_TIMEOUT_SECONDS:-300}"
RUN_LABEL="${RUN_LABEL:-manual}"
RESULTS_ROOT="${RESULTS_ROOT:-}"
RESET=true
SKIP_FIXTURE=false
MONITOR_PIDS=()
COMPOSE_FILES=(-f docker-compose.yml)

usage() {
  cat <<'EOF'
Uso:
  ./tests/run-capacity.sh <relational|polyglot> [opções]

Opções:
  --no-reset       Preserva volumes existentes antes da campanha.
  --skip-fixture   Não recria a fixture determinística.
  --help           Exibe esta ajuda.

Variáveis:
  ACCOUNT_COUNT=10000
  TRANSACTIONS_PER_ACCOUNT=100|500
  RESOURCE_PROFILE=component|equal
  RATES=250,500,1000,1500,2000
  WARMUP_DURATION=30s
  TEST_DURATION=2m
  PROJECTION_TIMEOUT_MS=5000
  CONSISTENCY_TIMEOUT_SECONDS=300
  RUN_LABEL=manual
  RESULTS_ROOT=/caminho/para/o/estudo

Exemplo:
  TRANSACTIONS_PER_ACCOUNT=100 RESOURCE_PROFILE=component \
    ./tests/run-capacity.sh relational
EOF
}

while (($# > 0)); do
  case "$1" in
    --no-reset)
      RESET=false
      ;;
    --skip-fixture)
      SKIP_FIXTURE=true
      ;;
    --help|-h)
      usage
      exit 0
      ;;
    *)
      printf 'Opção desconhecida: %s\n' "$1" >&2
      usage >&2
      exit 2
      ;;
  esac
  shift
done

if [[ "${SCENARIO}" != "relational" && "${SCENARIO}" != "polyglot" ]]; then
  usage >&2
  exit 2
fi
if [[ "${RESOURCE_PROFILE}" != "component" && "${RESOURCE_PROFILE}" != "equal" ]]; then
  printf 'RESOURCE_PROFILE deve ser component ou equal.\n' >&2
  exit 2
fi
if ! [[ "${ACCOUNT_COUNT}" =~ ^[1-9][0-9]*$ && "${TRANSACTIONS_PER_ACCOUNT}" =~ ^[1-9][0-9]*$ ]]; then
  printf 'ACCOUNT_COUNT e TRANSACTIONS_PER_ACCOUNT devem ser inteiros positivos.\n' >&2
  exit 2
fi
if ! [[ "${RATES}" =~ ^[1-9][0-9]*(,[1-9][0-9]*)*$ ]]; then
  printf 'RATES deve ser uma lista de inteiros positivos separada por vírgulas.\n' >&2
  exit 2
fi

for command_name in curl docker free go iostat jq mpstat vmstat; do
  if ! command -v "${command_name}" >/dev/null 2>&1; then
    printf 'Comando obrigatório não encontrado: %s\n' "${command_name}" >&2
    exit 1
  fi
done

if [[ "${RESOURCE_PROFILE}" == "equal" ]]; then
  COMPOSE_FILES+=(-f tests/docker-compose.equal-budget.yml)
fi

compose() {
  docker compose "${COMPOSE_FILES[@]}" "$@"
}

case "${SCENARIO}" in
  relational)
    PROFILE=relational
    WRITE_URL="http://localhost:${API_RELATIONAL_PORT:-8081}/transactions"
    READ_URL="http://localhost:${API_RELATIONAL_PORT:-8081}/accounts"
    DBSTATS_URL="http://localhost:${API_RELATIONAL_PORT:-8081}/debug/dbstats"
    POSTGRES_SERVICE=api-relational
    ;;
  polyglot)
    PROFILE=polyglot
    WRITE_URL="http://localhost:${API_COMMAND_PORT:-8082}/transactions"
    READ_URL="http://localhost:${API_QUERY_PORT:-8083}/accounts"
    DBSTATS_URL="http://localhost:${API_COMMAND_PORT:-8082}/debug/dbstats"
    POSTGRES_SERVICE=api-command
    ;;
esac

readonly TIMESTAMP="$(date -u +'%Y%m%dT%H%M%SZ')"
readonly SAFE_LABEL="${RUN_LABEL//[^a-zA-Z0-9_.-]/-}"
if [[ -z "${RESULTS_ROOT}" ]]; then
  RESULTS_ROOT="${SCRIPT_DIR}/results-capacity/${TIMESTAMP}-manual"
fi
readonly RESULTS_ROOT
readonly RAW_RESULTS_DIR="${RESULTS_ROOT}/raw"
readonly RESULT_DIR="${RAW_RESULTS_DIR}/${TIMESTAMP}-${SCENARIO}-${TRANSACTIONS_PER_ACCOUNT}tpa-${RESOURCE_PROFILE}-${SAFE_LABEL}"
if [[ -e "${RESULT_DIR}" ]]; then
  printf 'O diretório de resultados já existe e não será sobrescrito: %s\n' "${RESULT_DIR}" >&2
  exit 1
fi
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
  MONITOR_PIDS=()
}

trap stop_monitors EXIT INT TERM

start_monitors() {
  local output_dir="$1"

  mpstat -P ALL 1 >"${output_dir}/mpstat.log" &
  MONITOR_PIDS+=("$!")

  iostat -xz 1 >"${output_dir}/iostat.log" &
  MONITOR_PIDS+=("$!")

  vmstat 1 >"${output_dir}/vmstat.log" &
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
  ) >"${output_dir}/docker-stats.csv" &
  MONITOR_PIDS+=("$!")

  (
    while true; do
      timestamp="$(date -u +'%Y-%m-%dT%H:%M:%SZ')"
      stats="$(curl --silent --max-time 1 "${DBSTATS_URL}" || true)"
      if ! jq -e . >/dev/null 2>&1 <<<"${stats}"; then
        stats='{}'
      fi
      jq -cn --arg timestamp "${timestamp}" --argjson stats "${stats}" \
        '{timestamp: $timestamp, stats: $stats}'
      sleep 1
    done
  ) >"${output_dir}/dbstats.jsonl" &
  MONITOR_PIDS+=("$!")
}

polyglot_state() {
  local postgres_state rabbit_state mongo_total

  postgres_state="$(compose --profile polyglot exec -T postgres-command sh -lc \
    'psql -U "$POSTGRES_USER" -d "$POSTGRES_DB" -At -F "|" -c "SELECT (SELECT COUNT(*) FROM transactions), COUNT(*) FILTER (WHERE NOT published) FROM outbox_events;"')"
  rabbit_state="$(compose --profile polyglot exec -T rabbitmq \
    rabbitmqctl -q list_queues name messages_ready messages_unacknowledged |
    awk '$1 == "transactions" {print $2 "|" $3}')"
  mongo_total="$(compose --profile polyglot exec -T mongodb sh -lc \
    'mongosh --quiet --username "$MONGO_INITDB_ROOT_USERNAME" --password "$MONGO_INITDB_ROOT_PASSWORD" --authenticationDatabase admin "$MONGO_INITDB_DATABASE" --eval '\''const r=db.account_statements.aggregate([{$group:{_id:null,total:{$sum:"$transaction_count"}}}]).toArray(); print(r.length ? r[0].total.toString() : "0")'\''')"

  printf '%s|%s|%s\n' "${postgres_state}" "${rabbit_state:-0|0}" "${mongo_total}"
}

wait_for_consistency() {
  local output_file="$1"
  local deadline=$((SECONDS + CONSISTENCY_TIMEOUT_SECONDS))

  if [[ "${SCENARIO}" == "relational" ]]; then
    compose --profile relational exec -T postgres-relational sh -lc \
      'psql -U "$POSTGRES_USER" -d "$POSTGRES_DB" -Atc "SELECT COUNT(*) FROM transactions;"' \
      >"${output_file}"
    return 0
  fi

  printf 'timestamp|postgres_total|outbox_pending|rabbit_ready|rabbit_unacked|mongo_total\n' >"${output_file}"
  while ((SECONDS < deadline)); do
    state="$(polyglot_state)"
    printf '%s|%s\n' "$(date -u +'%Y-%m-%dT%H:%M:%SZ')" "${state}" >>"${output_file}"
    IFS='|' read -r postgres_total outbox_pending rabbit_ready rabbit_unacked mongo_total <<<"${state}"
    if [[ "${postgres_total}" == "${mongo_total}" && "${outbox_pending}" == "0" && \
      "${rabbit_ready}" == "0" && "${rabbit_unacked}" == "0" ]]; then
      return 0
    fi
    sleep 2
  done

  printf 'Consistência não convergiu em %ss.\n' "${CONSISTENCY_TIMEOUT_SECONDS}" >&2
  return 1
}

cd "${PROJECT_ROOT}"

cat >"${RESULT_DIR}/campaign.env" <<EOF
SCENARIO=${SCENARIO}
ACCOUNT_COUNT=${ACCOUNT_COUNT}
TRANSACTIONS_PER_ACCOUNT=${TRANSACTIONS_PER_ACCOUNT}
RESOURCE_PROFILE=${RESOURCE_PROFILE}
RATES=${RATES}
WARMUP_DURATION=${WARMUP_DURATION}
TEST_DURATION=${TEST_DURATION}
RUN_LABEL=${RUN_LABEL}
EOF

uname -a >"${RESULT_DIR}/system.log"
lscpu >>"${RESULT_DIR}/system.log" 2>/dev/null || true
free -h >"${RESULT_DIR}/memory-system.log"
docker version >"${RESULT_DIR}/docker-version.log"
compose version >>"${RESULT_DIR}/docker-version.log"

if [[ "${RESET}" == true ]]; then
  compose --profile relational --profile polyglot down -v
fi

compose --profile "${PROFILE}" up -d --build --wait
compose --profile "${PROFILE}" ps >"${RESULT_DIR}/compose-before.log"

compose_config="$(compose --profile "${PROFILE}" config --format json)"
POSTGRES_DSN="$(jq -r --arg service "${POSTGRES_SERVICE}" '.services[$service].environment.POSTGRES_DSN' <<<"${compose_config}")"
if [[ "${SCENARIO}" == "relational" ]]; then
  postgres_host=postgres-relational
  postgres_port="$(jq -r '.services["postgres-relational"].ports[0].published' <<<"${compose_config}")"
else
  postgres_host=postgres-command
  postgres_port="$(jq -r '.services["postgres-command"].ports[0].published' <<<"${compose_config}")"
fi
POSTGRES_DSN="${POSTGRES_DSN/@${postgres_host}:5432/@127.0.0.1:${postgres_port}}"
MONGO_URI=""
MONGO_DATABASE=""
if [[ "${SCENARIO}" == "polyglot" ]]; then
  MONGO_URI="$(jq -r '.services["api-query"].environment.MONGO_URI' <<<"${compose_config}")"
  MONGO_DATABASE="$(jq -r '.services["api-query"].environment.MONGO_DATABASE' <<<"${compose_config}")"
  mongo_port="$(jq -r '.services.mongodb.ports[0].published' <<<"${compose_config}")"
  MONGO_URI="${MONGO_URI/@mongodb:27017/@127.0.0.1:${mongo_port}}"
fi

if [[ "${SKIP_FIXTURE}" == false ]]; then
  SCENARIO="${SCENARIO}" \
  ACCOUNT_COUNT="${ACCOUNT_COUNT}" \
  TRANSACTIONS_PER_ACCOUNT="${TRANSACTIONS_PER_ACCOUNT}" \
  POSTGRES_DSN="${POSTGRES_DSN}" \
  MONGO_URI="${MONGO_URI}" \
  MONGO_DATABASE="${MONGO_DATABASE}" \
    go run ./tests/fixturegen 2>&1 | tee "${RESULT_DIR}/fixture.log"
fi

IFS=',' read -r -a RATE_LEVELS <<<"${RATES}"
CAMPAIGN_EXIT_CODE=0
for index in "${!RATE_LEVELS[@]}"; do
  rate="${RATE_LEVELS[$index]}"
  level_dir="${RESULT_DIR}/rate-${rate}"
  mkdir -p "${level_dir}"
  chmod 0777 "${level_dir}"

  free -h >"${level_dir}/memory-before.log"
  compose --profile "${PROFILE}" ps >"${level_dir}/compose-before.log"
  start_monitors "${level_dir}"

  k6_name="tcc-k6-${SCENARIO}-${rate}-$$"
  set +e
  docker run --rm --name "${k6_name}" --network host \
    -v "${SCRIPT_DIR}:/tests:ro" \
    -v "${level_dir}:/results" \
    -e "WRITE_URL=${WRITE_URL}" \
    -e "READ_URL=${READ_URL}" \
    -e "ACCOUNT_COUNT=${ACCOUNT_COUNT}" \
    -e "TOTAL_RATE=${rate}" \
    -e "WARMUP_DURATION=${WARMUP_DURATION}" \
    -e "TEST_DURATION=${TEST_DURATION}" \
    -e "PROJECTION_TIMEOUT_MS=${PROJECTION_TIMEOUT_MS}" \
    grafana/k6 run --summary-export=/results/summary.json /tests/capacity-test.js \
    2>&1 | tee "${level_dir}/k6.log"
  k6_exit_code=${PIPESTATUS[0]}
  set -e
  printf '%d\n' "${k6_exit_code}" >"${level_dir}/exit-code"

  if ! wait_for_consistency "${level_dir}/consistency.log"; then
    printf '1\n' >"${level_dir}/consistency-failed"
    CAMPAIGN_EXIT_CODE=1
  fi

  stop_monitors
  free -h >"${level_dir}/memory-after.log"
  compose --profile "${PROFILE}" ps >"${level_dir}/compose-after.log"

  if ((k6_exit_code != 0)); then
    CAMPAIGN_EXIT_CODE=1
  fi

  if ((index + 1 < ${#RATE_LEVELS[@]})); then
    sleep 30
  fi
done

compose --profile "${PROFILE}" ps >"${RESULT_DIR}/compose-after.log"
printf 'Resultados salvos em %s\n' "${RESULT_DIR}"
printf 'Os containers permanecem ativos para inspeção.\n'
exit "${CAMPAIGN_EXIT_CODE}"
