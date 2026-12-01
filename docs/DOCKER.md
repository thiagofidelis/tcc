# Execução com Docker Compose

## Condições de operação do experimento

Esta configuração foi construída para benchmarks em uma máquina/rede de
testes. As APIs não possuem autenticação e expõem `pprof`; as APIs de escrita
também expõem `/debug/dbstats`. As portas HTTP são publicadas em `0.0.0.0` para
permitir acesso por ferramentas de carga externas. As portas dos bancos e do
RabbitMQ no host ficam restritas a `127.0.0.1`.

Mantenha o host em uma rede controlada e restrinja as portas HTTP por firewall.
Para acesso somente local, altere o endereço de publicação HTTP para
`127.0.0.1` em sua configuração local. Não exponha essa configuração de
benchmark diretamente à Internet.

As credenciais `admin/password` são exemplos para desenvolvimento local. Use
valores próprios no `.env` e não versione esse arquivo. Não há TLS configurado
entre os componentes. Um ambiente de produção exige autenticação, autorização,
segregação dos endpoints de diagnóstico e configuração própria de segurança.

Os testes usam transações sintéticas. O projeto não implementa um ledger
financeiro completo nem deve receber dados financeiros reais.

Copie o arquivo de exemplo caso queira sobrescrever credenciais ou portas:

```bash
cp .env.example .env
```

Use apenas caracteres URL-safe nas credenciais, pois os valores são inseridos
nas URLs de conexão dos serviços.

## Cenário A: relacional

```bash
docker compose --profile relational up --build
```

- API: `http://localhost:8081`
- Health: `http://localhost:8081/health`
- pprof: `http://localhost:8081/debug/pprof/`
- PostgreSQL: `127.0.0.1:5432`

## Cenário B: CQRS e persistência poliglota

```bash
docker compose --profile polyglot up --build
```

- Command API: `http://localhost:8082`
- Command health: `http://localhost:8082/health`
- Query API: `http://localhost:8083`
- Query health: `http://localhost:8083/health`
- Worker health: `http://localhost:8084/health`
- PostgreSQL: `127.0.0.1:5433`
- MongoDB: `127.0.0.1:27017`
- RabbitMQ AMQP: `127.0.0.1:5672`
- RabbitMQ Management: `http://127.0.0.1:15672`

## Encerramento e reset

Pare os containers preservando os dados usando o mesmo perfil iniciado:

```bash
docker compose --profile relational down
# ou
docker compose --profile polyglot down
```

Remova containers e todos os volumes para iniciar uma nova campanha limpa:

```bash
docker compose --profile relational --profile polyglot down -v
```

## Preparação e teste de carga

Cada campanha deve começar com volumes vazios. O `seed.js` cria as mesmas
10.000 contas nos dois cenários e aguarda cada conta estar disponível na API de
leitura. Dessa forma, as leituras do teste principal devem retornar `200`.

### Cenário A

```bash
docker compose --profile relational up -d --build --wait

docker run --rm --network host \
  -v "$PWD/tests:/tests:ro" \
  -e WRITE_URL=http://localhost:8081/transactions \
  -e READ_URL=http://localhost:8081/accounts \
  grafana/k6 run /tests/seed.js

docker run --rm --network host \
  -v "$PWD/tests:/tests:ro" \
  -e WRITE_URL=http://localhost:8081/transactions \
  -e READ_URL=http://localhost:8081/accounts \
  grafana/k6 run /tests/load-test.js
```

### Cenário B

```bash
docker compose --profile polyglot up -d --build --wait

docker run --rm --network host \
  -v "$PWD/tests:/tests:ro" \
  -e WRITE_URL=http://localhost:8082/transactions \
  -e READ_URL=http://localhost:8083/accounts \
  grafana/k6 run /tests/seed.js

docker run --rm --network host \
  -v "$PWD/tests:/tests:ro" \
  -e WRITE_URL=http://localhost:8082/transactions \
  -e READ_URL=http://localhost:8083/accounts \
  grafana/k6 run /tests/load-test.js
```

Use o mesmo `ACCOUNT_COUNT` no seed e no teste principal caso queira alterar a
quantidade padrão:

```bash
-e ACCOUNT_COUNT=10000
```

## Estudo de capacidade

A suíte formal com carga de chegada constante, massas de 1 e 5 milhões de
transações, perfis de recursos comparáveis e cinco repetições está documentada
em [`tests/README.md`](../tests/README.md).

```bash
./tests/run-capacity-study.sh discovery
./tests/run-capacity-study.sh formal
```
