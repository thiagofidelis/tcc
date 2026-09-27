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

-- Otimiza a busca das 100 transações mais recentes de uma conta.
CREATE INDEX idx_transactions_account_created_at
    ON transactions(account_id, created_at DESC);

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