# Estudo de capacidade

A interpretação da campanha após a otimização do relay está documentada em
[`RELAY-BATCH-CAPACITY-CONCLUSIONS.md`](RELAY-BATCH-CAPACITY-CONCLUSIONS.md).
A campanha serial anterior permanece documentada em
[`CAPACITY-STUDY-CONCLUSIONS.md`](CAPACITY-STUDY-CONCLUSIONS.md).

Os dados selecionados dessas duas campanhas são distribuídos como anexos da
release `v1.0.0-tcc`. Consulte
[pacotes de evidências](../docs/BENCHMARK-ARTIFACTS.md) para download, verificação
de integridade, ambiente registrado e procedimento de reprodução da análise.

Esta suíte compara o Cenário A (PostgreSQL relacional) com o Cenário B
(CQRS poliglota) usando carga de chegada constante e proporção exata de 80% de
leituras e 20% de escritas. O teste histórico baseado em VUs continua disponível
em `load-test.js`; para as medições formais, use `capacity-test.js` e os scripts
desta pasta.

## Dependências

- Docker com Compose
- Go
- `curl`, `jq` e Python 3
- `sysstat` (`mpstat` e `iostat`) e `procps` (`vmstat`)

O K6 é executado em container e não requer Node.js nem instalação local.

## Massa de dados

O gerador em `fixturegen` cria uma massa determinística e equivalente nos dois
cenários. No PostgreSQL ele usa `COPY`; no MongoDB, `BulkWrite`. O documento do
MongoDB mantém o saldo, a contagem total, os IDs já processados para
idempotência e somente as 100 transações mais recentes.

Volumes recomendados:

- 1 milhão: `ACCOUNT_COUNT=10000` e `TRANSACTIONS_PER_ACCOUNT=100`.
- 5 milhões: `ACCOUNT_COUNT=10000` e `TRANSACTIONS_PER_ACCOUNT=500`.

## Execução manual

Cada execução limpa os volumes, sobe apenas o perfil solicitado, gera a massa,
faz 30 segundos de aquecimento e mede por 2 minutos em cada taxa. Sem
`RESULTS_ROOT`, uma execução manual cria automaticamente um estudo exclusivo em
`tests/results-capacity/<timestamp>-manual/raw/`.

```bash
ACCOUNT_COUNT=10000 TRANSACTIONS_PER_ACCOUNT=100 \
  RESOURCE_PROFILE=component ./tests/run-capacity.sh relational

ACCOUNT_COUNT=10000 TRANSACTIONS_PER_ACCOUNT=100 \
  RESOURCE_PROFILE=component ./tests/run-capacity.sh polyglot
```

Para agrupar execuções manuais relacionadas no mesmo estudo, informe a mesma
raiz explicitamente:

```bash
RESULTS_ROOT="$PWD/tests/results-capacity/minha-campanha" \
  ./tests/run-capacity.sh relational

RESULTS_ROOT="$PWD/tests/results-capacity/minha-campanha" \
  ./tests/run-capacity.sh polyglot
```

Para testar taxas específicas:

```bash
RATES=250,500,1000,1500,2000 \
  WARMUP_DURATION=30s TEST_DURATION=2m \
  ./tests/run-capacity.sh polyglot
```

Use `--no-reset` para preservar os volumes e `--skip-fixture` para reutilizar a
massa já carregada. Essa combinação é útil durante uma investigação, mas não
deve ser usada entre repetições formais.

## Campanha completa

```bash
./tests/run-capacity-study.sh discovery
./tests/run-capacity-study.sh formal
```

O comando `formal` reutiliza automaticamente o estudo criado pelo último
`discovery`. Também é possível selecionar um estudo explicitamente com
`STUDY_ID=meu-estudo`.

Ou execute as duas fases sequencialmente:

```bash
./tests/run-capacity-study.sh all
```

Cada estudo possui esta estrutura e nunca lê resultados de outro estudo:

```text
tests/results-capacity/
└── study-<timestamp>/
    ├── study.env
    ├── raw/
    │   └── <execuções individuais>/
    ├── CAPACITY-REPORT.md
    ├── capacity-runs.csv
    ├── capacity-aggregate.csv
    ├── capacity-resources.csv
    └── formal-rates.env
```

Os resultados em `raw/` não são sobrescritos. Reutilizar um `STUDY_ID` em
uma nova descoberta ou repetir a fase formal no mesmo estudo é bloqueado para
evitar mistura estatística. Apenas o arquivo interno que aponta para o estudo
mais recente é atualizado.

Os CSVs, o relatório Markdown e `formal-rates.env` são artefatos derivados:
eles são regenerados conforme o estudo avança, sempre usando exclusivamente o
conteúdo de `raw/` daquele estudo.

A descoberta percorre as taxas configuradas e seleciona para a fase formal a
maior taxa em que ambos os cenários passam. A fase formal executa a quantidade
configurada em `REPETITIONS` — cinco por padrão — por cenário, histórico e
perfil. Uma campanha completa pode levar várias horas.

Os perfis de recursos são:

- `component`: mantém 1 CPU e 512 MiB por aplicação Go.
- `equal`: atribui ao Cenário A o mesmo orçamento agregado de CPU e memória do
  conjunto de processos do Cenário B, evitando uma comparação desigual.

Os critérios de aprovação incluem p95 de leitura e escrita abaixo de 500 ms,
erros abaixo de 1%, nenhuma iteração descartada e convergência da projeção do
MongoDB. Além dos resumos K6, cada execução salva métricas de CPU, memória,
disco, containers, pool do PostgreSQL, filas e consistência final.

## Consolidação estatística

```bash
# Consolida automaticamente o último estudo.
python3 tests/summarize-capacity.py

# Ou seleciona um estudo explicitamente.
python3 tests/summarize-capacity.py tests/results-capacity/study-20260927T190000Z
```

O comando gera dados por execução, agregados com média, mediana, desvio padrão
e intervalo de confiança de 95%, além de um relatório Markdown.

## Perfis de CPU e heap

Com o cenário desejado em execução:

```bash
PROFILE_SECONDS=30 ./tests/capture-pprof.sh relational
PROFILE_SECONDS=30 ./tests/capture-pprof.sh polyglot
```

Os perfis são gravados em `tests/profiles/` e podem ser analisados com
`go tool pprof`.
