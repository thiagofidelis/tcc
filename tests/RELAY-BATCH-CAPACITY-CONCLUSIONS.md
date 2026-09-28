# Análise da campanha após otimização do relay

Campanha analisada: `relay-batch-20260928-v2`.

Comparação histórica: `gargalo-20260927-v3`, que utilizava publicação,
confirmação e atualização da outbox de forma serial por evento.

## Resumo executivo

A otimização do relay removeu o gargalo fim a fim observado na implementação
serial. A capacidade sustentável compartilhada pelo Cenário A e pelo Cenário B
subiu de `500 req/s` para `1.250 req/s`, um aumento de **150%**. Em
`1.000 req/s`, o p95 de propagação do Cenário B caiu de aproximadamente
`5,02 s` para `0,60 s`, redução próxima de **88%**.

Na taxa formal de `1.250 req/s`:

- Com orçamento total igual, o Cenário B reduziu o p95 médio de leitura em
  **35,1%**, reduziu o consumo médio de CPU em **25,4%** e consumiu **2,48
  vezes** a memória do Cenário A.
- No perfil por componente, o Cenário B reduziu o p95 médio de leitura em
  **75,8%** e o p95 médio de escrita em **94,1%**, usando **11,1%** mais CPU e
  **2,34 vezes** a memória.
- A projeção poliglota apresentou p95 médio entre `438,84 ms` e `489,96 ms`,
  muito abaixo do SLO de `5 s`. Todas as repetições convergiram já na primeira
  verificação pós-carga, com outbox e RabbitMQ vazios.
- O Cenário B apresentou três picos isolados no p95 de escrita. Eles coincidiram
  com espera no pool do PostgreSQL de comando; por isso a mediana, entre
  `2,62 ms` e `2,70 ms`, descreve melhor o comportamento típico que a média.
- Uma repetição formal poliglota no perfil `equal` falhou o critério estrito
  por executar `119.999` de `120.000` leituras. O K6 registrou zero iterações
  descartadas, zero erros e uma escrita adicional. Trata-se de efeito de
  fronteira temporal do gerador, preservado no resultado como falha estrita.

A nova implementação comprova que a limitação anterior pertencia ao relay
serial, não ao padrão CQRS em si. Entretanto, sob orçamento total igual, o
relacional ainda sustentou `1.500 req/s`, enquanto o poliglota sustentou
`1.250 req/s`. O novo gargalo apareceu no caminho de leitura do Cenário B,
principalmente em `api-query` e MongoDB, próximos do limite de 1 CPU.

## Método

A campanha executou 68 medições isoladas:

- 28 execuções de descoberta: dois cenários, dois perfis e sete taxas entre
  `750` e `3.000 req/s`;
- 40 execuções formais: dez repetições por cenário e perfil;
- proporção constante de 80% de leituras e 20% de escritas;
- 30 segundos de aquecimento e 2 minutos de medição;
- fixture determinística com 10.000 contas e 100 transações por conta,
  totalizando 1 milhão de transações iniciais;
- volumes recriados antes de cada campanha;
- taxa formal escolhida antes das repetições como a maior taxa aprovada por
  ambos os cenários: `1.250 req/s`.

O perfil `equal` atribuiu `5,5 CPUs` e `4 GiB` a cada arquitetura. O perfil
`component` manteve `1 CPU` e `512 MiB` por aplicação Go, `1 CPU` e `1 GiB`
por banco e `0,5 CPU` e `512 MiB` para o RabbitMQ. Assim, no perfil
`component`, o Cenário B possui orçamento agregado maior por possuir mais
componentes.

As estatísticas abaixo usam somente `formal-rep-01` a `formal-rep-10`. A
execução de descoberta na mesma taxa não foi misturada às estimativas formais.
Os intervalos são intervalos t de 95% para dez repetições. CPU corresponde à
soma da utilização média dos containers de aplicação e infraestrutura,
expressa em núcleos; o K6 foi excluído. Memória foi estimada aplicando o
percentual médio do `docker stats` ao limite de cada container.

## Capacidade encontrada

Uma taxa foi considerada sustentável somente quando cumpriu latência, erros,
entrega da carga, ausência de iterações descartadas, projeção abaixo de 5
segundos e consistência final.

| Perfil | Cenário A | Cenário B | Maior taxa compartilhada |
|---|---:|---:|---:|
| `equal` | 1.500 req/s | 1.250 req/s | **1.250 req/s** |
| `component` | 1.250 req/s | 1.250 req/s | **1.250 req/s** |

Na campanha serial anterior, a maior taxa sustentável do Cenário B foi
`500 req/s` nos dois perfis. A alteração para `1.250 req/s` representa
capacidade 2,5 vezes maior. Em `1.000 req/s`, onde o relay antigo atingia o
timeout de projeção, os novos resultados foram:

| Perfil | Projeção serial | Projeção em lote | Redução |
|---|---:|---:|---:|
| `equal` | 5.024,20 ms | 601,00 ms | **88,0%** |
| `component` | 5.025,00 ms | 607,00 ms | **87,9%** |

Esses pontos são execuções únicas de descoberta e devem ser interpretados como
evidência descritiva. A evidência formal está em `1.250 req/s`.

## Resultado formal com orçamento igual

| Cenário | Aprovação estrita | p95 leitura: média (IC 95%) | p95 escrita: média / mediana | p95 projeção: média (IC 95%) |
|---|---:|---:|---:|---:|
| A — Relacional | 10/10 | 156,82 ms (155,59–158,04) | 109,42 / 109,80 ms | 122,16 ms (117,24–127,08) |
| B — Poliglota | 9/10 | 101,74 ms (99,96–103,52) | 48,74 / 2,70 ms | 489,96 ms (433,59–546,33) |

Na comparação pareada, o Cenário B foi mais rápido nas leituras nas dez
repetições. A diferença média foi `-55,08 ms`, com IC 95% de `-57,82` a
`-52,34 ms`, equivalente a redução de **35,1%**.

Na escrita, o Cenário B venceu em oito das dez repetições. A média caiu 55,5%,
mas duas repetições apresentaram p95 de `210,80 ms` e `253,06 ms`. O intervalo
pareado da diferença média foi de `-130,71` a `+9,33 ms`, cruzando zero. Logo,
não é adequado afirmar vantagem consistente na média de escrita sob este
perfil. A mediana de `2,70 ms`, contra `109,80 ms` no Cenário A, demonstra que
o comportamento típico foi melhor, mas com cauda operacional relevante.

A visibilidade da escrita foi mais lenta no Cenário B por causa da consistência
eventual: `+367,80 ms` em média, com IC 95% de `+310,17` a `+425,43 ms`.
Mesmo assim, o valor ficou com ampla margem abaixo do SLO de 5 segundos.

### Recursos efetivamente usados

| Cenário | CPU média (IC 95%) | Memória média (IC 95%) |
|---|---:|---:|
| A — Relacional | 2,859 núcleos (2,845–2,874) | 363,39 MiB (361,48–365,30) |
| B — Poliglota | 2,132 núcleos (2,022–2,243) | 902,08 MiB (892,18–911,97) |

O Cenário B usou **25,4% menos CPU**, mas **148,2% mais memória**. A maior
parte da CPU poliglota ficou em `api-query` e MongoDB. No relacional, a API
consumiu aproximadamente 1 núcleo e o PostgreSQL 1,85 núcleo.

O pool relacional permaneceu ocupado nas dez repetições: aproximadamente 283
mil esperas por repetição, com cerca de `13,7 ms` por aquisição. O sistema
continuou dentro do SLO, mas o dado mostra que a leitura agregada sobre o
histórico já exigia concorrência elevada no PostgreSQL.

## Resultado formal com limite por componente

| Cenário | Aprovação estrita | p95 leitura: média (IC 95%) | p95 escrita: média / mediana | p95 projeção: média (IC 95%) |
|---|---:|---:|---:|---:|
| A — Relacional | 10/10 | 415,77 ms (402,55–428,99) | 260,07 / 260,45 ms | 367,80 ms (338,50–397,10) |
| B — Poliglota | 10/10 | 100,79 ms (98,90–102,68) | 15,42 / 2,62 ms | 438,84 ms (384,97–492,70) |

O Cenário B foi mais rápido em todas as repetições tanto na leitura quanto na
escrita. A leitura caiu **75,8%**, diferença pareada média de `-314,98 ms`
(IC 95%: `-327,73` a `-302,22 ms`). A escrita caiu **94,1%**, diferença
pareada média de `-244,64 ms` (IC 95%: `-272,97` a `-216,32 ms`).

O PostgreSQL relacional, limitado a 1 CPU, permaneceu saturado: cerca de 332
mil esperas no pool por repetição e aproximadamente `68,7 ms` por aquisição.
O read model materializado evitou esse custo de agregação no caminho de
consulta.

| Cenário | CPU média (IC 95%) | Memória média (IC 95%) |
|---|---:|---:|
| A — Relacional | 1,847 núcleos (1,837–1,857) | 381,60 MiB (380,75–382,44) |
| B — Poliglota | 2,052 núcleos (2,031–2,073) | 891,37 MiB (887,04–895,69) |

O ganho de desempenho veio acompanhado de **11,1% mais CPU** e **133,6% mais
memória**. Este perfil demonstra escalabilidade por decomposição, não vantagem
sob custo total equivalente.

## A repetição 09 do perfil equal

O K6 exigia exatamente 120.000 leituras e 30.000 escritas. Na repetição 09 ele
executou 119.999 leituras e 30.001 escritas, mantendo o total esperado de
150.000 operações medidas. O único threshold reprovado foi a contagem exata de
leituras.

Não houve evidência de saturação ou falha da aplicação:

- `dropped_iterations` nativo do K6 igual a zero;
- zero erros HTTP e 100% dos checks aprovados;
- p95 de leitura de `101,09 ms` e escrita de `2,64 ms`;
- projeção p95 de `393 ms`;
- nenhuma espera no pool PostgreSQL de comando;
- consistência final atingida na primeira inspeção.

O relatório mantém a classificação estrita de 9/10. Em uma análise de
sensibilidade operacional, que tolera uma operação na fronteira temporal mas
continua exigindo zero `dropped_iterations`, o resultado é 10/10. Não houve
substituição nem exclusão da repetição.

## Novo gargalo e variabilidade de escrita

Em `1.500 req/s`, o Cenário B deixou de cumprir o SLO. O p95 de leitura chegou
a `1,79 s` no perfil `component` e `4,59 s` no `equal`. Durante essas execuções,
`api-query` e MongoDB consumiram aproximadamente 90% de CPU média cada, com
picos no limite de 1 CPU. O caminho de consulta passou a ser o principal
sintoma de saturação observado.

Na taxa formal, o PostgreSQL de comando normalmente operou com poucas conexões
e nenhuma espera. Três repetições apresentaram contenção transitória:

| Perfil / repetição | Esperas no pool | Espera acumulada | p95 escrita |
|---|---:|---:|---:|
| `component` / 01 | 412 | 10,12 s | 130,97 ms |
| `equal` / 07 | 703 | 17,23 s | 210,80 ms |
| `equal` / 10 | 2.262 | 56,92 s | 253,06 ms |

As esperas acumuladas somam o tempo de múltiplas goroutines e podem exceder a
duração de parede. O comportamento indica uma cauda ocasional no lado de
comando, possivelmente por contenção entre escritas, relay e manutenção interna
do PostgreSQL. Os dados disponíveis não isolam uma causa única.

## Consistência e integridade

Todas as 20 repetições poliglotas formais convergiram na primeira verificação
após o K6. Em todas elas:

- a contagem do PostgreSQL coincidiu com a soma de `transaction_count` no
  MongoDB;
- não havia evento não publicado na outbox;
- não havia mensagem pronta ou não confirmada no RabbitMQ.

Os testes unitários adicionais também aplicaram as mesmas transações em ordem
original, inversa, aleatória, duplicada e concorrente, obtendo o mesmo saldo,
contagem e janela determinística das 100 transações mais recentes. Isso sustenta
a delimitação de convergência idempotente independente de ordem adotada no TCC.

## Conclusão para o TCC

Uma formulação defensável é:

> A publicação em lote com confirmações correlacionadas e atualização agregada
> da outbox eliminou o gargalo serial do relay. A capacidade fim a fim
> compartilhada aumentou de 500 para 1.250 requisições por segundo, enquanto o
> p95 de propagação em 1.000 requisições por segundo caiu cerca de 88%. Sob
> orçamento total igual e na taxa formal, o modelo poliglota reduziu o p95 de
> leitura em 35% e consumiu menos CPU, ao custo de 2,48 vezes a memória e cerca
> de 368 ms adicionais para visibilidade da escrita. Sob limites por componente,
> o read model reduziu o p95 de leitura em 76%, evidenciando isolamento do
> histórico transacional. Contudo, o relacional ainda atingiu uma taxa máxima
> superior no perfil de orçamento igual, e o poliglota saturou o caminho de
> leitura em 1.500 requisições por segundo. Os resultados demonstram ganho
> substancial e condicionado, não superioridade universal do CQRS.

## Limitações

- Houve somente uma execução por taxa na descoberta; os limites são pontos da
  grade testada, não estimativas exatas do ponto de ruptura.
- Cada repetição mediu dois minutos. Testes de endurance podem revelar efeitos
  de checkpoint, compactação, garbage collection e crescimento da outbox.
- O teste ocorreu sequencialmente na mesma máquina e está sujeito a ruído do
  host, cache e variação térmica.
- A média dos p95 por execução não equivale ao p95 combinado de todas as
  requisições.
- A fixture formal possui 100 transações por conta. A campanha anterior com
  500 transações por conta continua relevante para analisar crescimento do
  histórico, mas não foi repetida após a otimização do relay.
- O perfil `component` concede mais recursos totais ao Cenário B; seus números
  não representam comparação de custo igual.
- A causa dos picos transitórios de escrita não foi isolada por profiling.

## Próximos passos opcionais

Para aprofundar o estudo sem alterar sua conclusão principal:

1. Capturar CPU e mutex profiles de `api-query`, MongoDB e `api-command` em
   `1.500 req/s`.
2. Executar um teste de endurance de 30 a 60 minutos em `1.250 req/s`.
3. Investigar os picos do pool de comando, comparando pool dedicado ao relay e
   controle de ritmo entre lotes.
4. Repetir a fixture de 500 transações por conta somente se o efeito do tamanho
   do histórico fizer parte da hipótese final do trabalho.
