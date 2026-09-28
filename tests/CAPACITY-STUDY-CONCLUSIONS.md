# Análise da campanha de capacidade

Campanha analisada: `gargalo-20260927-v3`.

## Resumo executivo

A campanha não sustenta a conclusão de que o Cenário B é globalmente mais
rápido. O resultado depende da métrica e do orçamento de recursos:

- Com orçamento total equivalente e `500 req/s`, o Cenário B reduziu o p95 de
  leitura entre 18,0% e 20,9%.
- No mesmo perfil, o Cenário B aumentou o p95 de escrita entre 45,0% e 55,8%.
- A projeção assíncrona adicionou aproximadamente 0,46 a 0,48 segundo até a
  transação ficar disponível para leitura.
- No perfil `equal`, as diferenças HTTP absolutas ficaram abaixo de 1 ms e ambos
  os cenários atenderam todos os thresholds.
- O Cenário B consumiu entre 57,0% e 66,5% mais CPU efetiva e entre 165,6% e
  214,6% mais memória efetiva, apesar de os limites totais serem iguais.
- Sob o SLO fim a fim, que exige projeção em menos de 5 segundos, o Cenário A
  suportou taxas maiores. O relay da outbox tornou-se o gargalo do Cenário B a
  partir de `1.000 req/s`.

O ganho mais expressivo do Cenário B apareceu no perfil `component`, com 5
milhões de transações e apenas 1 CPU para cada PostgreSQL. Nesse caso, o modelo
pré-calculado do MongoDB manteve a leitura estável, enquanto o PostgreSQL do
Cenário A acumulou espera no pool. Esse resultado demonstra isolamento e
escalabilidade por componente, mas não representa uma comparação de custo igual.

## Método de análise

A campanha executou 80 medições:

- 40 medições de descoberta em `250`, `500`, `1.000`, `1.500` e
  `2.000 req/s`;
- 40 medições formais, com cinco repetições por combinação;
- proporção constante de 80% de leituras e 20% de escritas;
- 30 segundos de aquecimento e 2 minutos de medição;
- históricos de 100 e 500 transações por conta, totalizando 1 milhão e 5
  milhões de transações iniciais;
- perfis `component` e `equal`.

As estatísticas formais deste documento usam somente `formal-rep-01` a
`formal-rep-05`. As execuções foram comparadas em pares da mesma repetição. Os
intervalos apresentados são intervalos t de 95% para cinco repetições.

O arquivo automático `capacity-aggregate.csv` agrupa pela taxa e, em
`500 req/s`, combina a descoberta com as cinco repetições formais. Por isso,
suas linhas com seis execuções não foram usadas como estimativa formal neste
documento.

## Resultado principal com orçamento igual

O perfil `equal` atribuiu `5,5 CPUs` e `4 GiB` a cada arquitetura. No Cenário A,
o PostgreSQL recebeu 4,5 CPUs e 3,5 GiB e a API recebeu 1 CPU e 512 MiB. No
Cenário B, o mesmo orçamento foi dividido entre três aplicações Go,
PostgreSQL, MongoDB e RabbitMQ.

Todas as 20 execuções formais desse perfil concluíram `500 req/s`, sem erros
HTTP ou iterações descartadas.

| Histórico | Métrica | Cenário A: média (IC 95%) | Cenário B: média (IC 95%) | Variação do B |
|---:|---|---:|---:|---:|
| 100 TPA | p95 leitura | 1,587 ms (1,566–1,608) | 1,301 ms (1,278–1,325) | **-18,0%** |
| 100 TPA | p95 escrita | 1,468 ms (1,447–1,489) | 2,128 ms (2,099–2,157) | **+45,0%** |
| 100 TPA | p95 projeção | 2,000 ms | 474,610 ms (427,369–521,851) | **+472,610 ms** |
| 500 TPA | p95 leitura | 1,691 ms (1,688–1,694) | 1,337 ms (1,326–1,348) | **-20,9%** |
| 500 TPA | p95 escrita | 1,474 ms (1,449–1,500) | 2,297 ms (2,003–2,591) | **+55,8%** |
| 500 TPA | p95 projeção | 2,000 ms | 458,840 ms (372,316–545,364) | **+456,840 ms** |

Os intervalos pareados das diferenças não cruzaram zero:

| Histórico | Diferença B − A na leitura | Diferença B − A na escrita | Diferença B − A na projeção |
|---:|---:|---:|---:|
| 100 TPA | -0,286 ms (-0,325 a -0,247) | +0,660 ms (+0,628 a +0,692) | +472,610 ms (+425,369 a +519,851) |
| 500 TPA | -0,354 ms (-0,364 a -0,345) | +0,823 ms (+0,540 a +1,106) | +456,840 ms (+370,316 a +543,364) |

O Cenário B foi consistentemente mais rápido nas leituras e mais lento nas
escritas nas cinco repetições. Como existem somente cinco pares, o menor valor
possível de um teste de sinais bilateral é `p=0,0625`. Assim, os dados dão uma
indicação consistente, mas não justificam declarar significância estatística a
5% sem assumir normalidade das diferenças. Para o TCC, é mais seguro reportar
os efeitos, os intervalos e o tamanho da amostra.

### Recursos efetivamente utilizados

A CPU representa a soma das médias dos containers, em núcleos. A memória foi
estimada aplicando o percentual médio do `docker stats` ao limite de cada
container. O container do K6 foi excluído.

| Histórico | Cenário | CPU média | Memória média |
|---:|---|---:|---:|
| 100 TPA | Relacional | 0,603 núcleo | 230,8 MiB |
| 100 TPA | Poliglota | 1,004 núcleo | 726,1 MiB |
| 500 TPA | Relacional | 0,654 núcleo | 279,7 MiB |
| 500 TPA | Poliglota | 1,027 núcleo | 743,0 MiB |

Em `100 TPA`, o Cenário B usou 66,5% mais CPU e 3,15 vezes a memória do Cenário
A. Em `500 TPA`, usou 57,0% mais CPU e 2,66 vezes a memória. Os limites iguais
garantem teto de custo comparável, mas não significam consumo efetivo igual.

## Resultado com limite por componente

No perfil `component`, cada aplicação Go recebeu 1 CPU e 512 MiB, e cada
PostgreSQL recebeu 1 CPU e 1 GiB. Como o Cenário B possui mais componentes, seu
orçamento agregado é maior.

| Histórico | Cenário | p95 leitura: média / mediana | p95 escrita: média / mediana |
|---:|---|---:|---:|
| 100 TPA | Relacional | 72,195 / 1,579 ms | 53,061 / 1,467 ms |
| 100 TPA | Poliglota | 1,297 / 1,296 ms | 2,125 / 2,115 ms |
| 500 TPA | Relacional | 278,751 / 360,724 ms | 192,441 / 255,357 ms |
| 500 TPA | Poliglota | 1,338 / 1,329 ms | 2,195 / 2,182 ms |

O Cenário A apresentou alta variabilidade. Em `100 TPA`, quatro repetições
ficaram próximas de 1,58 ms, mas a quinta atingiu 354,66 ms na leitura e
259,44 ms na escrita. Em `500 TPA`, quatro das cinco repetições acumularam
espera no pool do PostgreSQL:

| Repetição | Esperas no pool | Espera acumulada | Espera média por aquisição |
|---:|---:|---:|---:|
| 1 | 0 | 0 s | 0 ms |
| 2 | 28.056 | 1.359,32 s | 48,45 ms |
| 3 | 67.288 | 3.303,22 s | 49,09 ms |
| 4 | 107.499 | 5.021,08 s | 46,71 ms |
| 5 | 102.441 | 4.853,41 s | 47,38 ms |

Com 5 milhões de registros e o PostgreSQL limitado a 1 CPU, as consultas de
saldo e das 100 transações recentes ocuparam as conexões por mais tempo. O
MongoDB devolveu um documento com saldo pré-calculado e as 100 transações já
materializadas. Essa diferença explica a estabilidade do Cenário B e confirma
o benefício do read model sob restrição por componente.

Ao elevar o PostgreSQL relacional para 4,5 CPUs no perfil `equal`, as esperas
do pool desapareceram e o p95 de leitura voltou para aproximadamente 1,69 ms.
Isso mostra que o resultado extremo do perfil `component` foi causado pelo
limite do banco relacional, e não por uma vantagem equivalente quando o custo
total é igualado.

## Capacidade encontrada na descoberta

`Sistema` considera todos os thresholds, incluindo projeção em menos de 5
segundos. `HTTP` considera apenas latência, erros, contagem de requisições e
iterações descartadas dos endpoints de leitura e escrita.

| Histórico | Recursos | Cenário A: sistema | Cenário B: sistema | Cenário A: HTTP | Cenário B: HTTP |
|---:|---|---:|---:|---:|---:|
| 100 TPA | component | 1.000 req/s | 500 req/s | 1.000 req/s | 1.500 req/s |
| 100 TPA | equal | 1.500 req/s | 500 req/s | 1.500 req/s | 1.500 req/s |
| 500 TPA | component | 500 req/s | 500 req/s | 500 req/s | 1.500 req/s |
| 500 TPA | equal | 1.500 req/s | 500 req/s | 1.500 req/s | 1.500 req/s |

O Cenário B manteve seus endpoints HTTP dentro dos limites até
`1.500 req/s`, mas deixou de cumprir o SLO de projeção a partir de
`1.000 req/s`. O probe encerra a espera em 5 segundos. Portanto, valores
próximos de 5 segundos nesse patamar são censurados pelo timeout e significam
que parte das projeções demorou pelo menos esse tempo.

A causa está alinhada à implementação atual do relay:

- o polling acontece a cada 500 ms;
- cada consulta busca no máximo 100 eventos;
- cada evento é publicado e confirmado individualmente;
- cada confirmação é seguida por um `UPDATE` individual;
- um mutex serializa todas as publicações.

O limite nominal do polling é 200 eventos por segundo, antes de considerar a
latência das confirmações e dos `UPDATEs`. Em uma carga total de
`1.000 req/s`, as escritas já chegam a 200 eventos por segundo. O relay fica
sem margem e a fila de eventos cresce, embora a consistência tenha convergido
depois que a carga terminou. A fotografia final registrou 5.015.120 transações
tanto no PostgreSQL quanto no MongoDB, nenhum evento pendente na outbox e
nenhuma mensagem pronta ou não confirmada no RabbitMQ. Não houve evidência de
perda de dados.

## Conclusão para o TCC

Os resultados confirmam parcialmente a hipótese de benefício da persistência
poliglota:

- O read model materializado desacoplou a leitura do tamanho do histórico e
  manteve baixa latência quando o PostgreSQL relacional ficou limitado a 1 CPU.
- Com orçamento total equivalente e em uma taxa segura, o ganho de leitura foi
  de 18% a 21%, mas representou apenas 0,29 a 0,35 ms em termos absolutos.
- O ganho veio acompanhado de escrita 45% a 56% mais lenta, maior consumo
  efetivo de CPU e memória, consistência eventual e maior complexidade
  operacional.
- Considerando o SLO de atualização do extrato, o Cenário B não aumentou a
  capacidade do sistema. O Cenário A chegou a `1.500 req/s` no perfil `equal`,
  enquanto o Cenário B ficou limitado a `500 req/s` pelo relay.

Uma formulação defensável para o trabalho é:

> A arquitetura CQRS com persistência poliglota reduziu a latência de leitura
> e isolou o read model do crescimento do histórico. O benefício foi expressivo
> quando os bancos receberam o mesmo limite individual, mas caiu para 18%–21%
> sob orçamento total equivalente. Na implementação avaliada, o processamento
> serial da outbox limitou a atualização do modelo de leitura e impediu ganho de
> capacidade fim a fim. Portanto, os resultados demonstram um trade-off entre
> latência de consulta, frescor dos dados, consumo de recursos e complexidade,
> e não superioridade geral da persistência poliglota.

## Limitações

- Houve apenas uma execução por taxa na descoberta.
- A etapa formal possui cinco repetições por combinação, o mínimo para uma
  estimativa inicial, mas insuficiente para testes não paramétricos fortes.
- Cada janela medida durou 2 minutos.
- Os cenários foram executados sequencialmente na mesma máquina, sujeitos a
  cache do sistema operacional, tarefas do host e variação térmica.
- A média dos p95 por execução não equivale ao p95 combinado de todas as
  requisições.
- O probe de projeção executou uma operação por segundo e censurou atrasos em 5
  segundos.
- A API relacional calcula o saldo sobre o histórico no momento da leitura. A
  API poliglota lê saldo e últimas transações já materializados. Essa diferença
  é intencional no experimento, mas deve ser descrita como parte do trade-off.

## Delimitação de consistência do modelo de leitura

O modelo de leitura foi projetado para convergência idempotente e independente
da ordem dos eventos `TransactionCreated`. O experimento não exige consistência
causal durante a janela de propagação. Regras financeiras permanecem no modelo
transacional, fonte de verdade do sistema.

Essa delimitação permite publicar e confirmar lotes sem particionamento por
conta. A equivalência final é verificada aplicando as mesmas transações em ordem
original, inversa, aleatória, duplicada e concorrente; saldo, contagem e a lista
determinística das 100 transações mais recentes devem convergir para o mesmo
resultado.

## Otimização implementada e próximo experimento

A implementação do relay passou a:

1. Processar continuamente enquanto houver backlog, usando o ticker somente
   quando a outbox estiver vazia ou ocorrer uma falha.
2. Publicar cada lote inteiro antes de aguardar as confirmações, mantendo a
   correlação entre mensagens, confirmações e retornos não roteáveis.
3. Atualizar em uma única operação somente os eventos confirmados.
4. Reutilizar o worker pool atual do consumer, sem impor ordenação por conta.

O relay continua sendo uma única instância; paralelização horizontal com
reservas e `FOR UPDATE SKIP LOCKED` permanece fora do escopo desta otimização.

A próxima campanha deve repetir a descoberta em `750`, `1.000`, `1.250` e
`1.500 req/s` e executar pelo menos dez repetições na nova taxa formal.

Esse experimento mostrará se o gargalo observado pertencia à arquitetura ou à
implementação serial anterior do relay.
