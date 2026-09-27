#!/usr/bin/env bash

set -Eeuo pipefail

readonly SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
readonly RESULTS_DIR="${SCRIPT_DIR}/results-capacity"

MODE="${1:-all}"
HISTORIES="${HISTORIES:-100,500}"
RESOURCE_PROFILES="${RESOURCE_PROFILES:-component,equal}"
DISCOVERY_RATES="${DISCOVERY_RATES:-250,500,1000,1500,2000}"
REPETITIONS="${REPETITIONS:-5}"

usage() {
  cat <<'EOF'
Uso:
  ./tests/run-capacity-study.sh <discovery|formal|all>

Variáveis:
  HISTORIES=100,500
  RESOURCE_PROFILES=component,equal
  DISCOVERY_RATES=250,500,1000,1500,2000
  REPETITIONS=5

Modos:
  discovery  Executa a curva de capacidade uma vez e seleciona as taxas formais.
  formal     Usa tests/results-capacity/formal-rates.env e executa cinco repetições.
  all        Executa discovery e formal em sequência.
EOF
}

if [[ "${MODE}" != "discovery" && "${MODE}" != "formal" && "${MODE}" != "all" ]]; then
  usage >&2
  exit 2
fi
if ! [[ "${REPETITIONS}" =~ ^[1-9][0-9]*$ ]]; then
  printf 'REPETITIONS deve ser um inteiro positivo.\n' >&2
  exit 2
fi

run_campaign() {
  local scenario="$1"
  local history="$2"
  local resource_profile="$3"
  local rates="$4"
  local label="$5"
  local exit_code

  printf '\nExecutando scenario=%s history=%s resources=%s rates=%s label=%s\n' \
    "${scenario}" "${history}" "${resource_profile}" "${rates}" "${label}"

  set +e
  ACCOUNT_COUNT=10000 \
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

  "${SCRIPT_DIR}/summarize-capacity.py" "${RESULTS_DIR}"
}

run_formal() {
  local rates_file="${RESULTS_DIR}/formal-rates.env"
  local history resource_profile scenario repetition variable rate

  if [[ ! -f "${rates_file}" ]]; then
    printf 'Arquivo de taxas formais não encontrado: %s\nExecute discovery primeiro.\n' "${rates_file}" >&2
    exit 1
  fi
  # O arquivo é gerado localmente pelo consolidador e contém apenas atribuições numéricas.
  source "${rates_file}"

  IFS=',' read -r -a history_values <<<"${HISTORIES}"
  IFS=',' read -r -a resource_values <<<"${RESOURCE_PROFILES}"
  for history in "${history_values[@]}"; do
    for resource_profile in "${resource_values[@]}"; do
      variable="FORMAL_RATE_${history}_${resource_profile^^}"
      rate="${!variable:-}"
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

  "${SCRIPT_DIR}/summarize-capacity.py" "${RESULTS_DIR}"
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

printf '\nEstudo concluído. Consulte %s/CAPACITY-REPORT.md\n' "${RESULTS_DIR}"
