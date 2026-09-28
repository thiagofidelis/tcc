package messaging

import (
	"context"
	"errors"
	"fmt"
	"sync"

	amqp "github.com/rabbitmq/amqp091-go"
)

const rabbitMQReturnBuffer = 256

type publisherConfirmation interface {
	WaitContext(ctx context.Context) (bool, error)
}

type publisherChannel interface {
	confirm(noWait bool) error
	notifyReturn(receiver chan amqp.Return) <-chan amqp.Return
	publishWithDeferredConfirmWithContext(
		ctx context.Context,
		exchange string,
		routingKey string,
		mandatory bool,
		immediate bool,
		message amqp.Publishing,
	) (publisherConfirmation, error)
}

type amqpPublisherChannel struct {
	channel *amqp.Channel
}

func (c amqpPublisherChannel) confirm(noWait bool) error {
	return c.channel.Confirm(noWait)
}

func (c amqpPublisherChannel) notifyReturn(receiver chan amqp.Return) <-chan amqp.Return {
	return c.channel.NotifyReturn(receiver)
}

func (c amqpPublisherChannel) publishWithDeferredConfirmWithContext(
	ctx context.Context,
	exchange string,
	routingKey string,
	mandatory bool,
	immediate bool,
	message amqp.Publishing,
) (publisherConfirmation, error) {
	return c.channel.PublishWithDeferredConfirmWithContext(
		ctx,
		exchange,
		routingKey,
		mandatory,
		immediate,
		message,
	)
}

// RabbitMQPublisher publishes persistent messages with broker confirmations.
// The mutex serializes channel use and keeps mandatory returns associated with
// the batch that produced them.
type RabbitMQPublisher struct {
	channel       publisherChannel
	returns       <-chan amqp.Return
	publishM      sync.Mutex
	batchSequence uint64
}

// NewRabbitMQPublisher enables publisher confirms on a reusable AMQP channel.
func NewRabbitMQPublisher(channel *amqp.Channel) (*RabbitMQPublisher, error) {
	if channel == nil {
		return nil, errors.New("initialize RabbitMQ publisher: nil channel")
	}

	return newRabbitMQPublisher(amqpPublisherChannel{channel: channel})
}

func newRabbitMQPublisher(channel publisherChannel) (*RabbitMQPublisher, error) {
	if err := channel.confirm(false); err != nil {
		return nil, fmt.Errorf("enable RabbitMQ publisher confirms: %w", err)
	}

	return &RabbitMQPublisher{
		channel: channel,
		returns: channel.notifyReturn(make(chan amqp.Return, rabbitMQReturnBuffer)),
	}, nil
}

// Publish sends one persistent message and waits for its broker confirmation.
func (p *RabbitMQPublisher) Publish(
	ctx context.Context,
	exchange string,
	routingKey string,
	payload []byte,
) error {
	confirmed, err := p.PublishBatch(ctx, exchange, routingKey, [][]byte{payload})
	if err != nil {
		return err
	}
	if len(confirmed) != 1 || !confirmed[0] {
		return errors.New("publish RabbitMQ message: message was not confirmed")
	}

	return nil
}

// PublishBatch publishes every message before waiting for their confirmations.
// The returned slice is aligned with payloads and only marks messages that were
// both acknowledged by the broker and not returned as unroutable.
func (p *RabbitMQPublisher) PublishBatch(
	ctx context.Context,
	exchange string,
	routingKey string,
	payloads [][]byte,
) ([]bool, error) {
	confirmed := make([]bool, len(payloads))
	if len(payloads) == 0 {
		return confirmed, nil
	}

	p.publishM.Lock()
	defer p.publishM.Unlock()

	if err := ctx.Err(); err != nil {
		return confirmed, fmt.Errorf("publish RabbitMQ message batch: %w", err)
	}

	p.batchSequence++
	confirmations := make([]publisherConfirmation, 0, len(payloads))
	messageIndexes := make(map[string]int, len(payloads))
	var batchErr error

	for index, payload := range payloads {
		messageID := fmt.Sprintf("outbox-%d-%d", p.batchSequence, index)
		confirmation, err := p.channel.publishWithDeferredConfirmWithContext(
			ctx,
			exchange,
			routingKey,
			true,
			false,
			amqp.Publishing{
				ContentType:  "application/json",
				DeliveryMode: amqp.Persistent,
				MessageId:    messageID,
				Body:         payload,
			},
		)
		if err != nil {
			batchErr = errors.Join(batchErr, fmt.Errorf("publish RabbitMQ message %d: %w", index, err))
			break
		}
		if confirmation == nil {
			batchErr = errors.Join(batchErr, fmt.Errorf("publish RabbitMQ message %d: broker confirmation unavailable", index))
			break
		}

		confirmations = append(confirmations, confirmation)
		messageIndexes[messageID] = index
	}

	for index, confirmation := range confirmations {
		acknowledged, err := confirmation.WaitContext(ctx)
		if err != nil {
			batchErr = errors.Join(batchErr, fmt.Errorf("wait for RabbitMQ publisher confirmation %d: %w", index, err))
			continue
		}
		if !acknowledged {
			batchErr = errors.Join(batchErr, fmt.Errorf("publish RabbitMQ message %d: broker negatively acknowledged message", index))
			continue
		}
		confirmed[index] = true
	}

	for {
		select {
		case returned, ok := <-p.returns:
			if !ok {
				for index := range confirmed {
					confirmed[index] = false
				}
				return confirmed, errors.Join(batchErr, errors.New("publish RabbitMQ message batch: return notification channel closed"))
			}

			index, found := messageIndexes[returned.MessageId]
			if !found {
				for candidate := range confirmed {
					confirmed[candidate] = false
				}
				batchErr = errors.Join(batchErr, fmt.Errorf(
					"RabbitMQ returned message with unknown correlation ID %q",
					returned.MessageId,
				))
				continue
			}

			confirmed[index] = false
			batchErr = errors.Join(batchErr, fmt.Errorf(
				"RabbitMQ returned unroutable message %d: code=%d text=%q exchange=%q routing_key=%q",
				index,
				returned.ReplyCode,
				returned.ReplyText,
				returned.Exchange,
				returned.RoutingKey,
			))
		default:
			return confirmed, batchErr
		}
	}
}
