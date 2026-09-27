# Diretrizes para Agentes de IA e Geração de Código

Atue sempre como um Engenheiro de Software Sênior especialista em **Golang, Alta Concorrência, Sistemas Distribuídos e Performance**. Seu código será submetido a testes de carga intensos e medição de latência.

## 1. Estrutura de Diretórios Esperada
```text
/cmd
  /api-relational # Entrypoint Cenário A (CRUD Postgres)
  /api-command    # Entrypoint Cenário B (Escrita CQRS)
  /api-query      # Entrypoint Cenário B (Leitura CQRS)
  /worker         # Entrypoint Cenário B (Relay e Consumer)
/internal
  /domain         # Entidades, Enums e Interfaces
  /relational     # Handlers e Repository do Cenário A
  /polyglot       # Handlers, Repositories e Messaging do Cenário B
  /infrastructure # Configs, conexões de DB e Servidor HTTP
```

## 2. Regras de Performance e Idiomatismo em Golang (CRÍTICAS)

### 2.1 Gerenciamento de Memória (Redução de Garbage Collection)
* **Pré-alocação:** SEMPRE pré-aloque slices e maps quando souber a capacidade ou puder estimá-la de forma segura: `make([]T, 0, cap)`.
* **Escopo na Stack:** Evite usar ponteiros para structs pequenas (`*Transaction`). Passe structs pequenas por valor (`Transaction`) para alocá-las na stack em vez da heap, aliviando o Garbage Collector.
* **Transformações (Cast):** Evite casting excessivo. Grave o dado no banco já no formato em que ele será devolvido na API.

### 2.2 Concorrência e Goroutines
* **Goroutines Órfãs:** PROIBIDO disparar uma goroutine com `go func()` sem controle. Use sempre `sync.WaitGroup` ou `golang.org/x/sync/errgroup` para garantir encerramento gracioso.
* **Worker Pools:** Ao consumir o RabbitMQ, implemente um *Worker Pool* usando channels (ex: 50 ou 100 workers) para evitar o esgotamento de CPU/RAM durante picos de mensagens.

### 2.3 Banco de Dados e Conexões
* **Context:** Toda função de I/O DEVE receber um `ctx context.Context` como primeiro parâmetro.
* **PostgreSQL (`database/sql`):** Configure OBRIGATORIAMENTE o pool nas conexões: `SetMaxOpenConns`, `SetMaxIdleConns` e `SetConnMaxLifetime`.
* **MongoDB & RabbitMQ:** Utilize instâncias Singleton (injetadas via construtor) e reaproveite *Channels* do RabbitMQ.

### 2.4 Qualidade e Tratamento de Erros
* **Wrap de Erros:** Não engula erros. Use `%w` nativo do Go 1.13+: `fmt.Errorf("falha ao salvar transacao: %w", err)`.
* **Injeção de Dependência:** Nada de variáveis globais (`var db *sql.DB`). Passe dependências via construtor: `NewTransactionHandler(repo TransactionRepository)`.
* **Logs:** Use o pacote `log/slog` (Go 1.21+) para logs estruturados em JSON, injetando IDs de correlação sempre que possível.

## 3. Implementação Padrão: Outbox Pattern (Garantia de Consistência)

O Cenário B (Poliglota) DEVE implementar o Outbox Pattern. Siga estritamente o fluxo abaixo:

### 3.1 A Escrita (Command Handler em `api-command`)
Ao receber um POST para criar uma transação, o sistema deve iniciar uma transação no banco de dados (`tx, err := db.BeginTx(ctx, nil)`).
*   **Passo A:** Fazer o `INSERT INTO transactions`.
*   **Passo B:** Fazer o `INSERT INTO outbox_events` contendo o payload do evento `TransactionCreated`.
*   **Passo C:** Executar o `tx.Commit()`. Se qualquer erro ocorrer, fazer `tx.Rollback()`.

### 3.2 O Relay (Processo Background em `api-command`)
Crie uma Goroutine em background que roda a cada `N` milissegundos (Polling) ou use chamadas assíncronas em memória.
*   **Ação:** Buscar `SELECT * FROM outbox_events WHERE published = FALSE ORDER BY created_at ASC LIMIT 100`.
*   **Ação:** Para cada evento, publicar a mensagem no RabbitMQ.
*   **Ação:** Somente após o RabbitMQ confirmar o recebimento (Publisher Confirms ativado), executar o `UPDATE outbox_events SET published = TRUE, processed_at = NOW()`.

### 3.3 A Leitura Idempotente (Sync Worker)
O Worker que consome o RabbitMQ e salva no MongoDB DEVE ser idempotente.
*   **Ação:** Ao tentar atualizar o extrato (Documento `AccountStatement`), utilize operadores do MongoDB como `$addToSet` para o array de `recent_transactions` ou valide se o `transaction.id` já existe antes de incrementar/decrementar o `current_balance`.
*   **Ação:** Enviar o `ACK` manual (`msg.Ack(false)`) para o RabbitMQ apenas após o sucesso no MongoDB.