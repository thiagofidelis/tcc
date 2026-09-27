package messaging

import (
	"context"
	"errors"
	"fmt"

	amqp "github.com/rabbitmq/amqp091-go"
)

// NewRabbitMQConnection creates a shared RabbitMQ connection and opens a
// reusable channel. The caller owns both resources and must close them during
// shutdown, closing the channel before the connection.
func NewRabbitMQConnection(ctx context.Context, connectionString string) (*amqp.Connection, *amqp.Channel, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, fmt.Errorf("connect to RabbitMQ: %w", err)
	}

	conn, err := amqp.Dial(connectionString)
	if err != nil {
		return nil, nil, fmt.Errorf("connect to RabbitMQ: %w", err)
	}

	channel, err := conn.Channel()
	if err != nil {
		if closeErr := conn.Close(); closeErr != nil {
			return nil, nil, fmt.Errorf("initialize RabbitMQ: %w", errors.Join(
				fmt.Errorf("open channel: %w", err),
				fmt.Errorf("close connection: %w", closeErr),
			))
		}
		return nil, nil, fmt.Errorf("open RabbitMQ channel: %w", err)
	}

	if err := ctx.Err(); err != nil {
		cleanupErr := errors.Join(
			wrapCloseError("close channel", channel.Close()),
			wrapCloseError("close connection", conn.Close()),
		)
		if cleanupErr != nil {
			return nil, nil, fmt.Errorf("initialize RabbitMQ: %w", errors.Join(err, cleanupErr))
		}
		return nil, nil, fmt.Errorf("connect to RabbitMQ: %w", err)
	}

	return conn, channel, nil
}

func wrapCloseError(operation string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%s: %w", operation, err)
}
