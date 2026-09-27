package messaging

import (
	"context"
	"errors"
	"fmt"
	"sync"

	amqp "github.com/rabbitmq/amqp091-go"
)

// RabbitMQPublisher publishes persistent messages with broker confirmations.
// The mutex serializes channel use and associates mandatory returns with the
// corresponding publish operation.
type RabbitMQPublisher struct {
	channel  *amqp.Channel
	returns  <-chan amqp.Return
	publishM sync.Mutex
}

// NewRabbitMQPublisher enables publisher confirms on a reusable AMQP channel.
func NewRabbitMQPublisher(channel *amqp.Channel) (*RabbitMQPublisher, error) {
	if channel == nil {
		return nil, errors.New("initialize RabbitMQ publisher: nil channel")
	}

	if err := channel.Confirm(false); err != nil {
		return nil, fmt.Errorf("enable RabbitMQ publisher confirms: %w", err)
	}

	return &RabbitMQPublisher{
		channel: channel,
		returns: channel.NotifyReturn(make(chan amqp.Return, 1)),
	}, nil
}

// Publish sends a persistent message and waits for the broker confirmation.
func (p *RabbitMQPublisher) Publish(
	ctx context.Context,
	exchange string,
	routingKey string,
	payload []byte,
) error {
	p.publishM.Lock()
	defer p.publishM.Unlock()

	if err := ctx.Err(); err != nil {
		return fmt.Errorf("publish RabbitMQ message: %w", err)
	}

	confirmation, err := p.channel.PublishWithDeferredConfirmWithContext(
		ctx,
		exchange,
		routingKey,
		true,
		false,
		amqp.Publishing{
			ContentType:  "application/json",
			DeliveryMode: amqp.Persistent,
			Body:         payload,
		},
	)
	if err != nil {
		return fmt.Errorf("publish RabbitMQ message: %w", err)
	}
	if confirmation == nil {
		return errors.New("publish RabbitMQ message: broker confirmation unavailable")
	}

	acknowledged, err := confirmation.WaitContext(ctx)
	if err != nil {
		return fmt.Errorf("wait for RabbitMQ publisher confirmation: %w", err)
	}

	select {
	case returned, ok := <-p.returns:
		if !ok {
			return errors.New("publish RabbitMQ message: return notification channel closed")
		}
		return fmt.Errorf(
			"RabbitMQ returned unroutable message: code=%d text=%q exchange=%q routing_key=%q",
			returned.ReplyCode,
			returned.ReplyText,
			returned.Exchange,
			returned.RoutingKey,
		)
	default:
	}

	if !acknowledged {
		return errors.New("publish RabbitMQ message: broker negatively acknowledged message")
	}

	return nil
}
