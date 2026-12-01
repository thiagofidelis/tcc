# Evidências experimentais da release v1.0.0-tcc

Os arquivos anexos da [release](https://github.com/thiagofidelis/tcc/releases/tag/v1.0.0-tcc)
preservam as medições selecionadas das duas campanhas de capacidade. As
medições originais foram feitas em setembro de 2026; a release de dezembro
organiza sua publicação. Não foi executada uma nova campanha para esta release.

## Campanhas e referência do código

| Estudo | Relay | Medições | Formais | Referência do código |
|---|---|---:|---:|---|
| `gargalo-20260927-v3` | Serial | 80 | 40; cinco repetições por combinação | `eb80f37` |
| `relay-batch-20260928-v2` | Em lote | 68 | 40; dez repetições por combinação | `0ad4fd5` |

As referências foram recuperadas do histórico de desenvolvimento. O harness da
época não gravava o hash Git dentro dos logs da campanha. O código de execução
e teste de carga da publicação corresponde ao commit `0ad4fd5`; os acréscimos
da release documentam, empacotam e licenciam o experimento. O código do relay
serial pode ser consultado no commit `eb80f37`.

## Downloads

- [Relay em lote — dados](https://github.com/thiagofidelis/tcc/releases/download/v1.0.0-tcc/benchmarks-relay-batch-20260928-v2.tar.gz)
  e [SHA-256](https://github.com/thiagofidelis/tcc/releases/download/v1.0.0-tcc/benchmarks-relay-batch-20260928-v2.tar.gz.sha256).
- [Relay serial — dados](https://github.com/thiagofidelis/tcc/releases/download/v1.0.0-tcc/benchmarks-gargalo-20260927-v3.tar.gz)
  e [SHA-256](https://github.com/thiagofidelis/tcc/releases/download/v1.0.0-tcc/benchmarks-gargalo-20260927-v3.tar.gz.sha256).

Cada pacote contém:

- `study.env` e `campaign.env`: parâmetros registrados;
- `raw/`: resumos K6, séries de `docker stats`, snapshots do pool PostgreSQL,
  código de saída do K6 e contagens de consistência;
- `capacity-runs.csv` e `capacity-resources.csv`: dados por execução;
- `capacity-aggregate.csv`: agregado histórico, que combina descoberta e formal
  quando as taxas coincidem;
- `formal-only-aggregate.csv` e `formal-only-REPORT.md`: somente repetições
  formais, para evitar misturá-las com a descoberta;
- `formal-rates.env`: taxas compartilhadas selecionadas;
- `HOST.json`: metadados selecionados do ambiente registrado;
- `MANIFEST.json`: arquivos incluídos, contagens, exclusões e hashes SHA-256.

Os arquivos de medição selecionados são copiados sem modificar os valores. Os
CSVs e relatórios são regenerados pelo consolidador publicado. Os caminhos da
coluna `path` são relativos ao estudo, sem nomes de usuário do host. Os
artefatos de origem permanecem locais e não são alterados pelo empacotamento.
Ficam fora dos pacotes os logs de aplicação/console, inventário completo do
host, credenciais, dumps, perfis e arquivos pessoais. As séries de host
`mpstat`/`iostat`/`vmstat` também não integram esta seleção pública.

## Ambiente registrado

Os metadados foram extraídos dos logs da campanha, sem usar a configuração
atual da máquina como substituição:

- processador Intel Core i7-9750H, 6 núcleos e 12 threads;
- arquitetura x86-64;
- RAM total reportada por `free -h`: aproximadamente 30 GiB;
- kernel Linux `7.0.0-34-generic`, identificado como Ubuntu nos registros;
- Docker Engine `29.8.1` e Docker Compose `v5.5.1` nos logs;
- builder declarado: `golang:1.25-alpine`;
- imagens declaradas: `postgres:15-alpine`, `mongo:7.0`,
  `rabbitmq:3-management-alpine` e `grafana/k6`.

A versão completa da distribuição, o modelo do disco, os digests das imagens
e as versões exatas do K6 e do compilador Go não foram registrados. As tags de
imagens são mutáveis; portanto, reproduzir os comandos não assegura os mesmos
binários nem os mesmos números de latência. O arquivo `go.sum` fixa os módulos
Go usados pelo projeto.

## Verificar e analisar sem executar carga

Baixe o pacote e seu checksum para o mesmo diretório. Exemplo para o relay em
lote:

```bash
sha256sum --check benchmarks-relay-batch-20260928-v2.tar.gz.sha256
tar -xzf benchmarks-relay-batch-20260928-v2.tar.gz

# Execute a partir da raiz do repositório, passando a pasta extraída.
python3 tests/summarize-capacity.py /caminho/relay-batch-20260928-v2
```

O consolidador regenera os arquivos derivados na pasta extraída e poderá
trocar a coluna `path` por caminhos absolutos locais. Ele agrupa pela taxa,
incluindo descoberta e formal. Para a análise formal, filtre `run_label` por
`formal-rep-` ou use o `formal-only-aggregate.csv` fornecido no pacote.

A interpretação principal, com comparações pareadas e intervalos de confiança,
é [a análise do relay em lote](../tests/RELAY-BATCH-CAPACITY-CONCLUSIONS.md).
Os relatórios automáticos apresentam estatísticas por cenário e não substituem
essa análise pareada. A repetição 09 de B no perfil `equal` permanece incluída,
com sua falha estrita de contagem.

## Refazer a campanha

Use a [suíte de capacidade](../tests/README.md) e a configuração do estudo
escolhido. A campanha final foi executada com:

```bash
STUDY_ID=reproducao-relay-batch \
ACCOUNT_COUNT=10000 HISTORIES=100 \
RESOURCE_PROFILES=equal,component \
DISCOVERY_RATES=750,1000,1250,1500,2000,2500,3000 \
REPETITIONS=10 \
./tests/run-capacity-study.sh all
```

Cada campanha de cenário/perfil/repetição recria os volumes. As taxas de uma
curva de descoberta compartilham a massa e os caches da mesma campanha. A
descoberta escolhe uma taxa compartilhada antes das repetições formais. O
perfil `equal` concede 5,5 CPUs e 4 GiB a cada cenário. O `component` concede
2 CPUs/1,5 GiB a A e 5,5 CPUs/4 GiB a B.

## Gerar novamente os pacotes locais

O empacotador usa somente a biblioteca padrão do Python e uma lista explícita
de arquivos. Ele não executa carga, não altera os dados de origem e recusa
sobrescrever um arquivo já gerado:

```bash
python3 tests/package-evidence.py \
  tests/results-capacity/relay-batch-20260928-v2
python3 tests/package-evidence.py \
  tests/results-capacity/gargalo-20260927-v3
```

A saída fica em `tests/release-assets/`, ignorado pelo Git. Os pacotes anexos da
release permitem consultar os dados sem clonar centenas de megabytes de logs.
