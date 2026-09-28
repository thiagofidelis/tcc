package worker

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/lib/pq"
)

const (
	outboxBatchSize  = 100
	outboxExchange   = "transactions"
	outboxRoutingKey = "transaction.created"

	selectPendingOutboxEventsQuery = `
		SELECT id, payload
		FROM outbox_events
		WHERE published = FALSE
		ORDER BY created_at ASC, id ASC
		LIMIT $1`

	markOutboxEventsPublishedQuery = `
		UPDATE outbox_events
		SET published = TRUE, processed_at = CURRENT_TIMESTAMP
		WHERE id = ANY($1::uuid[]) AND published = FALSE`
)

type outboxEvent struct {
	id      string
	payload []byte
}

type outboxStore interface {
	loadPending(ctx context.Context, limit int) ([]outboxEvent, error)
	markPublished(ctx context.Context, eventIDs []string) error
}

type postgresOutboxStore struct {
	db *sql.DB
}

func (s postgresOutboxStore) loadPending(ctx context.Context, limit int) (_ []outboxEvent, err error) {
	rows, err := s.db.QueryContext(ctx, selectPendingOutboxEventsQuery, limit)
	if err != nil {
		return nil, fmt.Errorf("query pending outbox events: %w", err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			err = errors.Join(err, fmt.Errorf("close pending outbox event rows: %w", closeErr))
		}
	}()

	events := make([]outboxEvent, 0, limit)
	for rows.Next() {
		var event outboxEvent
		if scanErr := rows.Scan(&event.id, &event.payload); scanErr != nil {
			return nil, fmt.Errorf("scan pending outbox event: %w", scanErr)
		}
		events = append(events, event)
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		return nil, fmt.Errorf("iterate pending outbox events: %w", rowsErr)
	}

	return events, nil
}

func (s postgresOutboxStore) markPublished(ctx context.Context, eventIDs []string) error {
	if len(eventIDs) == 0 {
		return nil
	}

	result, err := s.db.ExecContext(ctx, markOutboxEventsPublishedQuery, pq.Array(eventIDs))
	if err != nil {
		return fmt.Errorf("mark outbox events as published: %w", err)
	}

	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("count published outbox events: %w", err)
	}
	if rowsAffected != int64(len(eventIDs)) {
		return fmt.Errorf(
			"mark outbox events as published: updated %d of %d confirmed events",
			rowsAffected,
			len(eventIDs),
		)
	}

	return nil
}

// RabbitMQPublisher describes the publisher dependency used by the relay.
type RabbitMQPublisher interface {
	PublishBatch(ctx context.Context, exchange, routingKey string, payloads [][]byte) ([]bool, error)
}

// OutboxRelay publishes pending outbox events and marks confirmed events as
// processed.
type OutboxRelay struct {
	store     outboxStore
	publisher RabbitMQPublisher
}

// NewOutboxRelay creates an outbox relay with injected dependencies.
func NewOutboxRelay(db *sql.DB, publisher RabbitMQPublisher) *OutboxRelay {
	return newOutboxRelay(postgresOutboxStore{db: db}, publisher)
}

func newOutboxRelay(store outboxStore, publisher RabbitMQPublisher) *OutboxRelay {
	return &OutboxRelay{
		store:     store,
		publisher: publisher,
	}
}

// Start polls until ctx is cancelled. The caller must increment wg before
// starting this method in a goroutine.
func (r *OutboxRelay) Start(ctx context.Context, wg *sync.WaitGroup, pollInterval time.Duration) {
	defer wg.Done()

	if pollInterval <= 0 {
		slog.ErrorContext(ctx, "invalid outbox relay poll interval", slog.Duration("poll_interval", pollInterval))
		return
	}

	if err := r.drainPendingEvents(ctx); err != nil && !errors.Is(err, context.Canceled) {
		slog.ErrorContext(ctx, "failed to process outbox events", slog.Any("error", err))
	}

	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := r.drainPendingEvents(ctx); err != nil && !errors.Is(err, context.Canceled) {
				slog.ErrorContext(ctx, "failed to process outbox events", slog.Any("error", err))
			}
		}
	}
}

func (r *OutboxRelay) drainPendingEvents(ctx context.Context) error {
	for {
		processed, err := r.processPendingEvents(ctx)
		if err != nil {
			return err
		}
		if processed < outboxBatchSize {
			return nil
		}
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("drain pending outbox events: %w", err)
		}
	}
}

func (r *OutboxRelay) processPendingEvents(ctx context.Context) (int, error) {
	events, err := r.store.loadPending(ctx, outboxBatchSize)
	if err != nil {
		return 0, err
	}
	if len(events) == 0 {
		return 0, nil
	}

	payloads := make([][]byte, 0, len(events))
	for _, event := range events {
		payloads = append(payloads, event.payload)
	}

	confirmed, publishErr := r.publisher.PublishBatch(ctx, outboxExchange, outboxRoutingKey, payloads)
	if len(confirmed) != len(events) {
		return len(events), errors.Join(
			publishErr,
			fmt.Errorf("publish outbox batch: received %d confirmation results for %d events", len(confirmed), len(events)),
		)
	}

	confirmedEventIDs := make([]string, 0, len(events))
	for index, wasConfirmed := range confirmed {
		if wasConfirmed {
			confirmedEventIDs = append(confirmedEventIDs, events[index].id)
		}
	}

	markErr := r.store.markPublished(ctx, confirmedEventIDs)
	if publishErr != nil {
		publishErr = fmt.Errorf("publish outbox batch: %w", publishErr)
	}

	return len(events), errors.Join(publishErr, markErr)
}
