# Comparação dos cenários de benchmark

Data da campanha: 26 de setembro de 2026.

Este documento compara as seguintes execuções:

- Cenário A: monolito relacional com PostgreSQL.
- Cenário B: arquitetura poliglota sem índice em `account_id` no MongoDB.
- Cenário B: arquitetura poliglota com índice único em `account_id` no MongoDB.

## Resultados de carga

| Métrica | Relacional | Poliglota sem índice | Poliglota com índice |
|---|---:|---:|---:|
| Requisições concluídas | 32.166 | 21.607 | **37.502** |
| Throughput | 178,14 req/s | 119,57 req/s | **207,37 req/s** |
| Latência média | 170,42 ms | 743,21 ms | **2,45 ms** |
| Mediana | 3,93 ms | 197,92 ms | **2,13 ms** |
| p95 | 1.100,46 ms | 2.799,68 ms | **5,30 ms** |
| Latência máxima | 2.992,85 ms | 6.302,13 ms | **70,92 ms** |
| Falhas HTTP | 0% | 0% | 0% |
| Threshold `p(95) < 500 ms` | Falhou | Falhou | **Passou** |
| Leituras na carga efetiva | 79,3% | 65,4% | **80,0%** |

## Consumo de recursos

Os percentuais de CPU dos containers podem ultrapassar 100% quando há utilização de
mais de um núcleo. A CPU das aplicações Go do cenário poliglota corresponde à soma
de `api-command`, `api-query` e `worker`.

| Recurso médio | Relacional | Poliglota sem índice | Poliglota com índice |
|---|---:|---:|---:|
| CPU das aplicações Go | 28,06% | 20,84% | 29,23% |
| CPU PostgreSQL | 58,40% | 12,26% | 13,36% |
| CPU MongoDB | — | 96,01% | **27,90%** |
| CPU RabbitMQ | — | 29,34% | 32,28% |
| I/O wait do host | 0,20% | 23,15% | **0,59%** |
| CPU ociosa do host | 81,15% | 52,08% | 80,38% |

## Comparação direta: poliglota indexado versus relacional

O cenário poliglota com índice apresentou, em relação ao cenário relacional:

- aumento de 16,4% no throughput;
- aumento de 16,6% no total de requisições concluídas;
- redução de 98,6% na latência média;
- redução de 99,5% na latência p95;
- redução de 45,7% na mediana;
- atendimento ao threshold de p95 definido no K6.

## Validação de consistência do cenário poliglota indexado

Após o teste, as contagens observadas foram:

- PostgreSQL: 17.488 transações;
- outbox: 17.488 eventos publicados e nenhum pendente;
- RabbitMQ: nenhuma mensagem pronta ou não confirmada;
- MongoDB: 10.000 contas e 17.488 transações projetadas.

As contagens confirmam que todas as escritas foram propagadas até o modelo de leitura.

## Conclusão

O cenário poliglota não era inerentemente mais lento. A campanha sem índice era
dominada por varreduras completas da coleção do MongoDB, o que saturava o banco,
aumentava a espera por I/O e impedia que as leituras acompanhassem a taxa pretendida.

Com o índice em `account_id`, o cenário poliglota obteve o maior throughput e a menor
latência das três campanhas. O índice também restaurou a distribuição efetiva para
aproximadamente 80% de leituras e 20% de escritas.

Existe uma ressalva metodológica: o cenário poliglota utiliza mais processos e possui
um orçamento agregado de recursos maior que o cenário relacional. Assim, a conclusão
adequada para o TCC é:

> Sob os limites individuais configurados e com o modelo de leitura corretamente
> indexado, a arquitetura poliglota apresentou maior throughput e latência
> substancialmente menor que a arquitetura relacional nesta carga.

## Artefatos das campanhas

Os registros exploratórios originais permanecem locais e não fazem parte do
clone público:

- Relacional: `tests/results/20260926T150357Z-relational/`.
- Poliglota com índice: `tests/results/20260926T151005Z-polyglot/`.
- Poliglota sem índice: `tests/results-old/20260926T144215Z-polyglot/`.

Para a evidência principal do TCC, use as campanhas de capacidade distribuídas
nos [pacotes da release](../docs/BENCHMARK-ARTIFACTS.md), com metodologia de taxa
de chegada constante e repetições formais.
