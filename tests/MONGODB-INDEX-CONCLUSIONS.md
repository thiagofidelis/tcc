# Análise do índice do MongoDB

## Índice criado

A coleção `account_statements` possui um índice único em `account_id`:

```javascript
db.account_statements.createIndex(
  { account_id: 1 },
  {
    name: 'account_id_unique',
    unique: true,
  },
);
```

O índice é declarado em [`docs/mongo/01-init.js`](../docs/mongo/01-init.js) e o
diretório é montado em `/docker-entrypoint-initdb.d` pelo Docker Compose.

Os scripts desse diretório são executados pela imagem oficial do MongoDB somente na
primeira inicialização de um volume vazio. Em volumes existentes, a criação ou
alteração de índices deve ser feita por uma migração ou manualmente. A campanha com
índice usou o reset dos volumes para garantir a execução do script de inicialização.

## Consulta beneficiada

A API de leitura busca o extrato com o filtro:

```javascript
{ account_id: accountID }
```

Sem o índice, o MongoDB precisava percorrer a coleção para localizar a conta. Como o
seed contém 10.000 contas e a carga executa leituras continuamente, essas varreduras
se tornaram o principal gargalo do cenário poliglota.

O `explain("executionStats")` executado após a criação do índice confirmou:

- estágio `IXSCAN` usando `account_id_unique`;
- uma chave examinada;
- um documento examinado;
- um documento retornado.

## Impacto observado

Comparando a campanha poliglota sem índice com a campanha indexada:

| Métrica | Sem índice | Com índice | Variação |
|---|---:|---:|---:|
| Throughput | 119,57 req/s | 207,37 req/s | **+73,4%** |
| Latência média | 743,21 ms | 2,45 ms | **-99,67%** |
| p95 | 2.799,68 ms | 5,30 ms | **-99,81%** |
| CPU média do MongoDB | 96,01% | 27,90% | **-70,9%** |
| Memória média do MongoDB | 54,73% | 15,04% | **-72,5%** |
| I/O wait médio do host | 23,15% | 0,59% | **-97,5%** |

O seed das 10.000 contas também caiu de aproximadamente 3m20s para 2m01s.

## Conclusão

O índice faz parte da definição operacional da coleção e deve ser versionado junto
com a infraestrutura da aplicação. Sua presença é necessária tanto para garantir a
unicidade de `account_id` quanto para evitar varreduras completas nas leituras de
extrato.

Para ambientes evolutivos ou de produção, recomenda-se adotar migrações versionadas
para MongoDB. O script de inicialização é adequado para o ambiente reproduzível do
TCC, no qual as campanhas podem começar com volumes vazios.
