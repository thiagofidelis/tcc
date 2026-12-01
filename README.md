# TCC — Persistência relacional versus CQRS poliglota

Prova de conceito para comparar latência, capacidade sustentável, consumo de
recursos e consistência em um sistema de transações financeiras com 80% de
leituras e 20% de escritas.

| Cenário | Escrita | Leitura | Sincronização |
|---|---|---|---|
| A — Relacional | PostgreSQL | Saldo agregado e últimas 100 transações no PostgreSQL | Síncrona |
| B — Poliglota | PostgreSQL com outbox transacional | Extrato materializado no MongoDB | Relay em lote e RabbitMQ |

O PostgreSQL é a fonte de verdade. O saldo considera todas as transações da
conta; somente a lista recente é limitada a 100 itens. No Cenário B, a projeção
é idempotente e converge independentemente da ordem dos eventos, com
consistência eventual.

Este é um ambiente experimental para o TCC. As APIs não possuem autenticação,
os endpoints de diagnóstico estão habilitados e as credenciais padrão são de
exemplo. Execute em uma máquina/rede de testes; veja as
[condições de operação](docs/DOCKER.md#condições-de-operação-do-experimento).

## Execução local

Requisitos: Docker Engine com Compose. Para executar os testes Go, use Go 1.25
ou superior. Os scripts de benchmark usam Linux, Bash, Python 3, `curl`, `jq`,
`sysstat` e `procps`. O K6 roda em container e não requer Node.js.

```bash
git clone https://github.com/thiagofidelis/tcc.git
cd tcc
git checkout v1.0.0-tcc
cp .env.example .env

# Cenário A: http://localhost:8081
docker compose --profile relational up -d --build --wait
curl --fail http://localhost:8081/health
```

Para encerrar A e iniciar B:

```bash
docker compose --profile relational down
docker compose --profile polyglot up -d --build --wait
curl --fail http://localhost:8082/health
curl --fail http://localhost:8083/health
curl --fail http://localhost:8084/health
```

Em B, envie `POST /transactions` para a porta 8082 e consulte
`GET /accounts/{id}/statement` na porta 8083. Em A, ambas as rotas usam a
porta 8081. Exemplo de escrita em B:

```bash
curl --fail-with-body http://localhost:8082/transactions \
  -H 'Content-Type: application/json' \
  -d '{"account_id":"acc_demo","amount":10000,"operation":"CREDIT","description":"Exemplo","metadata":{"source":"manual"}}'
curl --fail-with-body http://localhost:8083/accounts/acc_demo/statement
```

A consulta em B pode retornar 404 até a primeira projeção da conta. Os testes
de carga inicializam a massa antes da medição e exigem 200 nas leituras.

Instruções completas, portas e reset de volumes: [docs/DOCKER.md](docs/DOCKER.md).

## Experimento e resultados

A campanha final `relay-batch-20260928-v2` usou 10.000 contas, 100 transações
iniciais por conta, 30 segundos de aquecimento e dois minutos de medição. Foram
28 medições de descoberta e 40 medições formais, com dez repetições por cenário
e perfil a 1.250 req/s.

O perfil `equal` iguala o orçamento total em 5,5 CPUs e 4 GiB. O perfil
`component` mantém limites por processo; nele o Cenário B recebe mais recursos
totais por ter mais componentes.

| Métrica formal | A, equal | B, equal | A, component | B, component |
|---|---:|---:|---:|---:|
| Média dos p95 de leitura | 156,82 ms | 101,74 ms | 415,77 ms | 100,79 ms |
| Média dos p95 de escrita | 109,42 ms | 48,74 ms | 260,07 ms | 15,42 ms |
| Média dos p95 de visibilidade | 122,16 ms | 489,96 ms | 367,80 ms | 438,84 ms |
| CPU média do conjunto | 2,859 núcleos | 2,132 núcleos | 1,847 núcleos | 2,052 núcleos |
| Memória média do conjunto | 363,39 MiB | 902,08 MiB | 381,60 MiB | 891,37 MiB |

B reduziu a latência de leitura em 35,1% no `equal` e 75,8% no `component`.
No orçamento igual, A atingiu 1.500 req/s sustentáveis, enquanto B atingiu
1.250 req/s. B consumiu mais memória e apresentou consistência eventual.
Portanto, os resultados indicam vantagens condicionadas à carga e ao orçamento.

O p95 de escrita de B teve outliers: no perfil `equal`, o intervalo de confiança
da diferença média pareada cruzou zero. Uma repetição de B nesse perfil falhou
o critério estrito por uma leitura a menos na fronteira temporal, embora tenha
apresentado zero erros HTTP e zero `dropped_iterations` nativo. Essa repetição
foi preservada. Consulte a
[análise completa](tests/RELAY-BATCH-CAPACITY-CONCLUSIONS.md), incluindo
intervalos de confiança e limitações.

Para reproduzir a campanha, com o host ocioso e um identificador novo:

```bash
STUDY_ID=minha-reproducao \
HISTORIES=100 \
RESOURCE_PROFILES=equal,component \
DISCOVERY_RATES=750,1000,1250,1500,2000,2500,3000 \
REPETITIONS=10 \
./tests/run-capacity-study.sh all
```

Esse comando remove os volumes dos cenários antes de cada campanha de
cenário/perfil/repetição e pode levar várias horas. As taxas de uma mesma curva
de descoberta são executadas em sequência sobre a massa daquela campanha.

Os [pacotes de evidências](docs/BENCHMARK-ARTIFACTS.md) acompanham a
[release v1.0.0-tcc](https://github.com/thiagofidelis/tcc/releases/tag/v1.0.0-tcc).
O procedimento, o ambiente registrado e a referência do código experimental
estão documentados junto aos pacotes.

## Documentação

- [Arquitetura e modelo de dados](docs/ARCHITECTURE.md).
- [Docker e operação experimental](docs/DOCKER.md).
- [Suíte de capacidade](tests/README.md).
- [Resultados finais com relay em lote](tests/RELAY-BATCH-CAPACITY-CONCLUSIONS.md).
- [Diagnóstico anterior com relay serial](tests/CAPACITY-STUDY-CONCLUSIONS.md).
- [Estudo exploratório do índice MongoDB](tests/MONGODB-INDEX-CONCLUSIONS.md).

Os estudos exploratórios usavam carga baseada em VUs; a campanha formal usa
taxa de chegada constante. Eles devem ser interpretados separadamente.

## Verificação do código

```bash
go test ./...
go vet ./...
docker compose config --quiet
```

## Citação e licença

Para o TCC, cite a versão
[v1.0.0-tcc](https://github.com/thiagofidelis/tcc/tree/v1.0.0-tcc), disponível
como release, e registre o hash completo retornado por:

```bash
git rev-parse 'v1.0.0-tcc^{commit}'
```

Metadados de citação: [CITATION.cff](CITATION.cff).

Copyright © 2026 Thiago Fidelis Silva. Código e documentação deste projeto
disponíveis sob a [licença MIT](LICENSE). As dependências e imagens de terceiros
mantêm suas próprias licenças.
