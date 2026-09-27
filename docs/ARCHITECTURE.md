# TCC: Arquitetura de Alta Concorrência - Relacional vs. Poliglota

## 1. Visão Geral do Projeto
Este projeto é uma Prova de Conceito (PoC) para avaliar o comportamento de sistemas sob estresse (alta concorrência e alto volume de dados). O objetivo é comparar a performance, o gargalo de I/O e a latência de duas abordagens de persistência aplicadas ao domínio de **Transações Financeiras (Ledger/Wallet)**.

**Cenário A: Baseline Relacional (Monolítico)**
* Padrão: CRUD tradicional.
* Banco de Dados: PostgreSQL.
* Comportamento: Leituras e escritas concorrem pelo mesmo pool de conexões e disco do banco de dados relacional.

**Cenário B: Persistência Poliglota (Event-Driven / CQRS)**
* Padrão: Command Query Responsibility Segregation (CQRS) + Outbox Pattern.
* Escrita (Ledger): PostgreSQL (garantia ACID).
* Leitura (Read Model/Extrato): MongoDB (Otimizado para consultas JSON/BSON rápidas).
* Mensageria (Sincronização): RabbitMQ (Garante a entrega e possibilita consistência eventual).

---

## 2. O Domínio e o Payload
A entidade principal é a `Transaction`. O sistema usa valores inteiros (`int64` em centavos) para operações financeiras e possui um campo `metadata` flexível.

Exemplo de Payload HTTP (POST /transactions):
```json
{
  "account_id": "acc_123456789",
  "amount": 15000,
  "operation": "DEBIT",
  "description": "Pagamento de fatura",
  "metadata": {
    "device_ip": "192.168.1.15",
    "channel": "MOBILE_APP"
  }
}
```

---

## 3. Scripts de Banco de Dados (PostgreSQL DDL)

O projeto utiliza o **Outbox Pattern** para garantir a consistência entre o Postgres e o RabbitMQ sem usar "Two-Phase Commits" (2PC).

```sql
-- 1. Tabela Principal (Source of Truth)
CREATE TABLE transactions (
    id VARCHAR(36) PRIMARY KEY,
    account_id VARCHAR(50) NOT NULL,
    amount BIGINT NOT NULL,
    operation VARCHAR(20) NOT NULL,
    status VARCHAR(20) NOT NULL,
    description VARCHAR(255),
    metadata JSONB,
    created_at TIMESTAMP WITH TIME ZONE DEFAULT CURRENT_TIMESTAMP
);

-- Índice B-Tree para buscas na base relacional (Cenário A)
CREATE INDEX idx_transactions_account ON transactions(account_id);

-- 2. Tabela de Eventos (Outbox Pattern para Cenário B)
CREATE TABLE outbox_events (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    aggregate_type VARCHAR(50) NOT NULL,
    aggregate_id VARCHAR(36) NOT NULL,
    event_type VARCHAR(50) NOT NULL,
    payload JSONB NOT NULL,
    published BOOLEAN DEFAULT FALSE,
    created_at TIMESTAMP WITH TIME ZONE DEFAULT CURRENT_TIMESTAMP,
    processed_at TIMESTAMP WITH TIME ZONE
);

-- Índice Parcial otimizado: Usado pelo Relay para buscar apenas mensagens pendentes
CREATE INDEX idx_outbox_unpublished ON outbox_events(created_at) WHERE published = FALSE;
```