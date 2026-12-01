# v1.0.0-tcc — Código e evidências do TCC

Versão de referência para citação e reprodução do estudo de persistência
relacional versus CQRS poliglota.

## Conteúdo

- Cenário A: API relacional com PostgreSQL.
- Cenário B: PostgreSQL, outbox, relay em lote, RabbitMQ, worker pool e MongoDB.
- Projeção idempotente, independente da ordem dos eventos, com extrato recente
  limitado a 100 itens e saldo calculado sobre todas as transações.
- Docker Compose com perfis isolados e comparação por componente ou orçamento
  agregado equivalente.
- Suíte K6 de capacidade, fixture determinística, coleta e consolidação.
- Licença MIT e metadados de citação em `CITATION.cff`.

## Evidências

Os anexos `benchmarks-relay-batch-20260928-v2.tar.gz` e
`benchmarks-gargalo-20260927-v3.tar.gz`, acompanhados de SHA-256, contêm os dados
selecionados das campanhas final e anterior. O empacotamento preserva os
resumos de medição e publica parâmetros e metadados selecionados do ambiente.
Consulte [o guia dos artefatos](https://github.com/thiagofidelis/tcc/blob/v1.0.0-tcc/docs/BENCHMARK-ARTIFACTS.md)
para detalhes.

As campanhas foram executadas em setembro de 2026. Esta release organiza a
publicação em dezembro; ela não representa uma nova medição. O código de
execução corresponde à referência `0ad4fd5` da campanha final.

## Resultado principal

Na taxa formal de 1.250 req/s, B reduziu a média dos p95 de leitura em 35,1%
com orçamento total igual e em 75,8% com limites por componente. O custo foi
maior consumo de memória e consistência eventual de aproximadamente meio
segundo. No orçamento igual, A sustentou 1.500 req/s e B, 1.250 req/s.

A comparação entre relay serial e em lote mostrou aumento da capacidade
compartilhada de 500 para 1.250 req/s. Esses resultados demonstram vantagens
condicionadas à carga e à configuração; não demonstram superioridade universal
do CQRS. Outliers e a repetição 09 com falha estrita de contagem permanecem nos
dados e na análise.

## Uso

Use a tag `v1.0.0-tcc` e registre o hash completo do commit para a citação.
As instruções de execução estão no README e os anexos acompanham esta release.

O ambiente é experimental, com dados sintéticos, credenciais de exemplo e
endpoints de diagnóstico habilitados. As APIs não possuem autenticação e as
portas HTTP são publicadas em todas as interfaces. Execute em rede controlada.
