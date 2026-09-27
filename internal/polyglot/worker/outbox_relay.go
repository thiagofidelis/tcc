package worker

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"
)

const (
	outboxExchange   = "transactions"
	outboxRoutingKey = "transaction.created"

	selectPendingOutboxEventsQuery = `
		SELECT id, payload
		FROM outbox_events
		WHERE published = FALSE
		ORDER BY created_at ASC
		LIMIT 100`

	markOutboxEventPublishedQuery = `
		UPDATE outbox_events
		SET published = TRUE, processed_at = CURRENT_TIMESTAMP
		WHERE id = $1`
)

// RabbitMQPublisher describes the publisher dependency used by the relay.
type RabbitMQPublisher interface {
	Publish(ctx context.Context, exchange, routingKey string, payload []byte) error
}

// OutboxRelay publishes pending outbox events and marks confirmed events as
// processed.
type OutboxRelay struct {
	db        *sql.DB
	publisher RabbitMQPublisher
}

// NewOutboxRelay creates an outbox relay with injected dependencies.
func NewOutboxRelay(db *sql.DB, publisher RabbitMQPublisher) *OutboxRelay {
	return &OutboxRelay{
		db:        db,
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

	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := r.processPendingEvents(ctx); err != nil && !errors.Is(err, context.Canceled) {
				slog.ErrorContext(ctx, "failed to process outbox events", slog.Any("error", err))
			}
		}
	}
}

func (r *OutboxRelay) processPendingEvents(ctx context.Context) (err error) {
	rows, err := r.db.QueryContext(ctx, selectPendingOutboxEventsQuery)
	if err != nil {
		return fmt.Errorf("query pending outbox events: %w", err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			wrappedCloseErr := fmt.Errorf("close pending outbox event rows: %w", closeErr)
			if err == nil {
				err = wrappedCloseErr
				return
			}
			err = errors.Join(err, wrappedCloseErr)
		}
	}()

	for rows.Next() {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return fmt.Errorf("process pending outbox events: %w", ctxErr)
		}

		var (
			eventID string
			payload []byte
		)
		if scanErr := rows.Scan(&eventID, &payload); scanErr != nil {
			slog.ErrorContext(ctx, "failed to scan outbox event", slog.Any("error", scanErr))
			continue
		}

		if publishErr := r.publisher.Publish(ctx, outboxExchange, outboxRoutingKey, payload); publishErr != nil {
			slog.ErrorContext(
				ctx,
				"failed to publish outbox event",
				slog.String("event_id", eventID),
				slog.Any("error", publishErr),
			)
			continue
		}

		if _, updateErr := r.db.ExecContext(ctx, markOutboxEventPublishedQuery, eventID); updateErr != nil {
			slog.ErrorContext(
				ctx,
				"failed to mark outbox event as published",
				slog.String("event_id", eventID),
				slog.Any("error", updateErr),
			)
		}
	}

	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate pending outbox events: %w", err)
	}

	return nil
}
