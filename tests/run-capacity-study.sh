#!/usr/bin/env bash

set -Eeuo pipefail

readonly SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
readonly RESULTS_BASE="${SCRIPT_DIR}/results-capacity"
readonly LATEST_STUDY_FILE="${RESULTS_BASE}/.latest-study"

MODE="${1:-all}"
ACCOUNT_COUNT="${ACCOUNT_COUNT:-10000}"
HISTORIES="${HISTORIES:-100,500}"
RESOURCE_PROFILES="${RESOURCE_PROFILES:-component,equal}"
DISCOVERY_RATES="${DISCOVERY_RATES:-250,500,1000,1500,2000}"
REPETITIONS="${REPETITIONS:-5}"
STUDY_ID="${STUDY_ID:-}"
STUDY_ROOT=""

usage() {
  cat <<'EOF'
Uso:
  ./tests/run-capacity-study.sh <discovery|formal|all>

Variáveis:
  STUDY_ID=identificador-opcional
  ACCOUNT_COUNT=10000
  HISTORIES=100,500
  RESOURCE_PROFILES=component,equal
  DISCOVERY_RATES=250,500,1000,1500,2000
  REPETITIONS=5

Modos:
  discovery  Cria um estudo isolado, executa a curva e seleciona as taxas formais.
  formal     Reutiliza o último estudo (ou STUDY_ID) e executa as repetições.
  all        Executa discovery e formal no mesmo estudo isolado.
EOF
}

validate_configuration() {
  if ! [[ "${ACCOUNT_COUNT}" =~ ^[1-9][0-9]*$ ]]; then
    printf 'ACCOUNT_COUNT deve ser um inteiro positivo.\n' >&2
    exit 2
  fi
  if ! [[ "${HISTORIES}" =~ ^[1-9][0-9]*(,[1-9][0-9]*)*$ ]]; then
    printf 'HISTORIES deve ser uma lista de inteiros positivos.\n' >&2
    exit 2
  fi
  if ! [[ "${RESOURCE_PROFILES}" =~ ^(component|equal)(,(component|equal))*$ ]]; then
    printf 'RESOURCE_PROFILES aceita apenas component e equal.\n' >&2
    exit 2
  fi
  if ! [[ "${DISCOVERY_RATES}" =~ ^[1-9][0-9]*(,[1-9][0-9]*)*$ ]]; then
    printf 'DISCOVERY_RATES deve ser uma lista de inteiros positivos.\n' >&2
    exit 2
  fi
  if ! [[ "${REPETITIONS}" =~ ^[1-9][0-9]*$ ]]; then
    printf 'REPETITIONS deve ser um inteiro positivo.\n' >&2
    exit 2
  fi
}

validate_study_id() {
  if ! [[ "${STUDY_ID}" =~ ^[a-zA-Z0-9][a-zA-Z0-9_.-]*$ ]]; then
    printf 'STUDY_ID deve conter apenas letras, números, ponto, hífen e underscore.\n' >&2
    exit 2
  fi
}

create_study() {
  if [[ -z "${STUDY_ID}" ]]; then
    STUDY_ID="study-$(date -u +'%Y%m%dT%H%M%SZ')"
  fi
  validate_study_id

  STUDY_ROOT="${RESULTS_BASE}/${STUDY_ID}"
  if [[ -e "${STUDY_ROOT}" ]]; then
    printf 'O estudo já existe e não será alterado: %s\nUse outro STUDY_ID.\n' "${STUDY_ROOT}" >&2
    exit 1
  fi

  mkdir -p "${STUDY_ROOT}/raw"
  cat >"${STUDY_ROOT}/study.env" <<EOF
STUDY_ID=${STUDY_ID}
ACCOUNT_COUNT=${ACCOUNT_COUNT}
HISTORIES=${HISTORIES}
RESOURCE_PROFILES=${RESOURCE_PROFILES}
DISCOVERY_RATES=${DISCOVERY_RATES}
REPETITIONS=${REPETITIONS}
EOF
  printf '%s\n' "${STUDY_ID}" >"${LATEST_STUDY_FILE}"
}

load_study() {
  local selected_study_id metadata_key metadata_value existing_formal

  if [[ -z "${STUDY_ID}" ]]; then
    if [[ ! -f "${LATEST_STUDY_FILE}" ]]; then
      printf 'Nenhum estudo anterior encontrado. Execute discovery primeiro.\n' >&2
      exit 1
    fi
    IFS= read -r STUDY_ID <"${LATEST_STUDY_FILE}"
  fi
  validate_study_id

  selected_study_id="${STUDY_ID}"
  STUDY_ROOT="${RESULTS_BASE}/${STUDY_ID}"
  if [[ ! -f "${STUDY_ROOT}/study.env" ]]; then
    printf 'Metadados do estudo não encontrados: %s/study.env\n' "${STUDY_ROOT}" >&2
    exit 1
  fi

  while IFS='=' read -r metadata_key metadata_value; do
    case "${metadata_key}" in
      STUDY_ID)
        STUDY_ID="${metadata_value}"
        ;;
      ACCOUNT_COUNT)
        ACCOUNT_COUNT="${metadata_value}"
        ;;
      HISTORIES)
        HISTORIES="${metadata_value}"
        ;;
      RESOURCE_PROFILES)
        RESOURCE_PROFILES="${metadata_value}"
        ;;
      DISCOVERY_RATES)
        DISCOVERY_RATES="${metadata_value}"
        ;;
      REPETITIONS)
        REPETITIONS="${metadata_value}"
        ;;
      "")
        ;;
      *)
        printf 'Metadado desconhecido em study.env: %s\n' "${metadata_key}" >&2
        exit 1
        ;;
    esac
  done <"${STUDY_ROOT}/study.env"

  if [[ "${STUDY_ID}" != "${selected_study_id}" ]]; then
    printf 'STUDY_ID divergente em %s/study.env\n' "${STUDY_ROOT}" >&2
    exit 1
  fi
  validate_study_id
  validate_configuration

  existing_formal="$(find "${STUDY_ROOT}/raw" -mindepth 1 -maxdepth 1 -type d -name '*-formal-rep-*' -print -quit)"
  if [[ -n "${existing_formal}" ]]; then
    printf 'O estudo já contém resultados formais e não será ampliado: %s\n' "${STUDY_ROOT}" >&2
    exit 1
  fi
}

if [[ "${MODE}" != "discovery" && "${MODE}" != "formal" && "${MODE}" != "all" ]]; then
  usage >&2
  exit 2
fi

validate_configuration
mkdir -p "${RESULTS_BASE}"
if [[ "${MODE}" == "formal" ]]; then
  load_study
else
  create_study
fi
readonly STUDY_ID STUDY_ROOT

run_campaign() {
  local scenario="$1"
  local history="$2"
  local resource_profile="$3"
  local rates="$4"
  local label="$5"
  local exit_code

  printf '\nExecutando study=%s scenario=%s history=%s resources=%s rates=%s label=%s\n' \
    "${STUDY_ID}" "${scenario}" "${history}" "${resource_profile}" "${rates}" "${label}"

  set +e
  RESULTS_ROOT="${STUDY_ROOT}" \
  ACCOUNT_COUNT="${ACCOUNT_COUNT}" \
  TRANSACTIONS_PER_ACCOUNT="${history}" \
  RESOURCE_PROFILE="${resource_profile}" \
  RATES="${rates}" \
  RUN_LABEL="${label}" \
    "${SCRIPT_DIR}/run-capacity.sh" "${scenario}"
  exit_code=$?
  set -e

  if ((exit_code != 0)); then
    printf 'Campanha terminou com código %d; thresholds ou consistência devem ser inspecionados.\n' \
      "${exit_code}" >&2
  fi
}

summarize_study() {
  "${SCRIPT_DIR}/summarize-capacity.py" "${STUDY_ROOT}"
}

run_discovery() {
  local history resource_profile scenario

  IFS=',' read -r -a history_values <<<"${HISTORIES}"
  IFS=',' read -r -a resource_values <<<"${RESOURCE_PROFILES}"
  for history in "${history_values[@]}"; do
    for resource_profile in "${resource_values[@]}"; do
      for scenario in relational polyglot; do
        run_campaign \
          "${scenario}" \
          "${history}" \
          "${resource_profile}" \
          "${DISCOVERY_RATES}" \
          "discovery"
      done
    done
  done

  summarize_study
}

run_formal() {
  local rates_file="${STUDY_ROOT}/formal-rates.env"
  local history resource_profile scenario repetition variable rate
  local rates_key rates_value
  local -A formal_rates=()

  if [[ ! -f "${rates_file}" ]]; then
    printf 'Arquivo de taxas formais não encontrado: %s\nExecute discovery primeiro.\n' "${rates_file}" >&2
    exit 1
  fi
  while IFS='=' read -r rates_key rates_value; do
    if [[ -z "${rates_key}" || "${rates_key}" == \#* ]]; then
      continue
    fi
    if ! [[ "${rates_key}" =~ ^FORMAL_RATE_[0-9]+_(COMPONENT|EQUAL)$ &&
      "${rates_value}" =~ ^[1-9][0-9]*$ ]]; then
      printf 'Taxa formal inválida em %s: %s=%s\n' \
        "${rates_file}" "${rates_key}" "${rates_value}" >&2
      exit 1
    fi
    formal_rates["${rates_key}"]="${rates_value}"
  done <"${rates_file}"

  IFS=',' read -r -a history_values <<<"${HISTORIES}"
  IFS=',' read -r -a resource_values <<<"${RESOURCE_PROFILES}"
  for history in "${history_values[@]}"; do
    for resource_profile in "${resource_values[@]}"; do
      variable="FORMAL_RATE_${history}_${resource_profile^^}"
      rate="${formal_rates[${variable}]:-}"
      if [[ -z "${rate}" ]]; then
        printf 'Nenhuma taxa formal selecionada para history=%s resources=%s.\n' \
          "${history}" "${resource_profile}" >&2
        continue
      fi

      for repetition in $(seq 1 "${REPETITIONS}"); do
        for scenario in relational polyglot; do
          run_campaign \
            "${scenario}" \
            "${history}" \
            "${resource_profile}" \
            "${rate}" \
            "formal-rep-$(printf '%02d' "${repetition}")"
        done
      done
    done
  done

  summarize_study
}

case "${MODE}" in
  discovery)
    run_discovery
    ;;
  formal)
    run_formal
    ;;
  all)
    run_discovery
    run_formal
    ;;
esac

printf '\nEstudo concluído. ID: %s\nRelatório: %s/CAPACITY-REPORT.md\n' \
  "${STUDY_ID}" "${STUDY_ROOT}"
