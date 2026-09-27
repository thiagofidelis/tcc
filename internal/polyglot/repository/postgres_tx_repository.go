package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"tcc/internal/domain"
)

const (
	insertTransactionQuery = `
		INSERT INTO transactions (
			id,
			account_id,
			amount,
			operation,
			status,
			description,
			metadata,
			created_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7::jsonb, $8)`

	insertOutboxEventQuery = `
		INSERT INTO outbox_events (
			aggregate_type,
			aggregate_id,
			event_type,
			payload
		) VALUES ('Transaction', $1, 'TransactionCreated', $2::jsonb)`
)

// PostgresTransactionRepository persists transactions and their outbox events.
type PostgresTransactionRepository struct {
	db *sql.DB
}

var _ domain.TransactionRepository = (*PostgresTransactionRepository)(nil)

// NewPostgresTransactionRepository creates a repository backed by db.
func NewPostgresTransactionRepository(db *sql.DB) *PostgresTransactionRepository {
	return &PostgresTransactionRepository{db: db}
}

// Create atomically persists a transaction and its TransactionCreated event.
func (r *PostgresTransactionRepository) Create(ctx context.Context, transaction domain.Transaction) (err error) {
	dbTx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin transaction creation: %w", err)
	}

	committed := false
	defer func() {
		if committed {
			return
		}

		if rollbackErr := dbTx.Rollback(); rollbackErr != nil && !errors.Is(rollbackErr, sql.ErrTxDone) {
			wrappedRollbackErr := fmt.Errorf("rollback transaction creation: %w", rollbackErr)
			if err == nil {
				err = wrappedRollbackErr
				return
			}
			err = errors.Join(err, wrappedRollbackErr)
		}
	}()

	metadataJSON, err := json.Marshal(transaction.Metadata)
	if err != nil {
		return fmt.Errorf("serialize transaction metadata: %w", err)
	}

	if _, err = dbTx.ExecContext(
		ctx,
		insertTransactionQuery,
		transaction.ID,
		transaction.AccountID,
		transaction.Amount,
		transaction.Operation,
		transaction.Status,
		transaction.Description,
		metadataJSON,
		transaction.CreatedAt,
	); err != nil {
		return fmt.Errorf("insert transaction: %w", err)
	}

	payload, err := json.Marshal(transaction)
	if err != nil {
		return fmt.Errorf("serialize TransactionCreated payload: %w", err)
	}

	if _, err = dbTx.ExecContext(
		ctx,
		insertOutboxEventQuery,
		transaction.ID,
		payload,
	); err != nil {
		return fmt.Errorf("insert TransactionCreated outbox event: %w", err)
	}

	if err = dbTx.Commit(); err != nil {
		return fmt.Errorf("commit transaction creation: %w", err)
	}

	committed = true
	return nil
}
