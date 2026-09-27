package worker

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sync"

	"tcc/internal/domain"

	amqp "github.com/rabbitmq/amqp091-go"
)

// MongoReadRepository describes the read-model dependency used by the sync
// consumer.
type MongoReadRepository interface {
	UpdateAccountStatement(ctx context.Context, transaction domain.Transaction) error
}

// SyncConsumer synchronizes TransactionCreated messages with the MongoDB read
// model.
type SyncConsumer struct {
	channel    *amqp.Channel
	repository MongoReadRepository
}

// NewSyncConsumer creates a consumer with injected dependencies.
func NewSyncConsumer(channel *amqp.Channel, repository MongoReadRepository) *SyncConsumer {
	return &SyncConsumer{
		channel:    channel,
		repository: repository,
	}
}

// Start consumes messages until the context is cancelled or RabbitMQ closes
// the delivery channel. The caller must increment wg before starting this
// method in a goroutine.
func (c *SyncConsumer) Start(
	ctx context.Context,
	wg *sync.WaitGroup,
	queueName string,
	concurrency int,
) error {
	defer wg.Done()

	if concurrency <= 0 {
		return fmt.Errorf("start sync consumer: concurrency must be positive, got %d", concurrency)
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("start sync consumer: %w", err)
	}

	if err := c.channel.Qos(concurrency, 0, false); err != nil {
		return fmt.Errorf("configure RabbitMQ consumer QoS: %w", err)
	}

	deliveries, err := c.channel.Consume(
		queueName,
		"",
		false,
		false,
		false,
		false,
		nil,
	)
	if err != nil {
		return fmt.Errorf("consume RabbitMQ queue %q: %w", queueName, err)
	}

	var workers sync.WaitGroup
	workers.Add(concurrency)
	wg.Add(concurrency)

	for workerID := 0; workerID < concurrency; workerID++ {
		go func(id int) {
			defer workers.Done()
			defer wg.Done()
			c.consumeMessages(ctx, id, deliveries)
		}(workerID)
	}

	workers.Wait()
	return nil
}

func (c *SyncConsumer) consumeMessages(
	ctx context.Context,
	workerID int,
	deliveries <-chan amqp.Delivery,
) {
	for {
		select {
		case <-ctx.Done():
			return
		case message, ok := <-deliveries:
			if !ok {
				return
			}
			c.processMessage(ctx, workerID, message)
		}
	}
}

func (c *SyncConsumer) processMessage(ctx context.Context, workerID int, message amqp.Delivery) {
	var transaction domain.Transaction
	if err := json.Unmarshal(message.Body, &transaction); err != nil {
		c.rejectMessage(
			ctx,
			workerID,
			message,
			fmt.Errorf("decode TransactionCreated message: %w", err),
		)
		return
	}

	if err := c.repository.UpdateAccountStatement(ctx, transaction); err != nil {
		c.rejectMessage(
			ctx,
			workerID,
			message,
			fmt.Errorf("update account statement for transaction %q: %w", transaction.ID, err),
		)
		return
	}

	if err := message.Ack(false); err != nil {
		wrappedErr := fmt.Errorf("acknowledge transaction %q: %w", transaction.ID, err)
		slog.ErrorContext(
			ctx,
			"failed to acknowledge synchronized transaction",
			slog.Int("worker_id", workerID),
			slog.String("transaction_id", transaction.ID),
			slog.Any("error", wrappedErr),
		)

		if nackErr := message.Nack(false, true); nackErr != nil {
			slog.ErrorContext(
				ctx,
				"failed to requeue transaction after acknowledgement error",
				slog.Int("worker_id", workerID),
				slog.String("transaction_id", transaction.ID),
				slog.Any("error", fmt.Errorf("negative acknowledge transaction: %w", nackErr)),
			)
		}
	}
}

func (c *SyncConsumer) rejectMessage(
	ctx context.Context,
	workerID int,
	message amqp.Delivery,
	processingErr error,
) {
	slog.ErrorContext(
		ctx,
		"failed to process synchronization message",
		slog.Int("worker_id", workerID),
		slog.Any("error", processingErr),
	)

	if err := message.Nack(false, true); err != nil {
		slog.ErrorContext(
			ctx,
			"failed to requeue synchronization message",
			slog.Int("worker_id", workerID),
			slog.Any("error", fmt.Errorf("negative acknowledge message: %w", err)),
		)
	}
}
