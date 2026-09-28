package messaging

import (
	"context"
	"errors"
	"reflect"
	"testing"

	amqp "github.com/rabbitmq/amqp091-go"
)

type fakeConfirmation struct {
	ack    bool
	err    error
	before func()
}

func (c fakeConfirmation) WaitContext(_ context.Context) (bool, error) {
	if c.before != nil {
		c.before()
	}
	return c.ack, c.err
}

type fakePublisherChannel struct {
	confirmErr   error
	publishErrAt int
	acks         []bool
	returnAt     map[int]bool
	returns      chan amqp.Return
	messages     []amqp.Publishing
	waited       int
}

func (c *fakePublisherChannel) confirm(_ bool) error {
	return c.confirmErr
}

func (c *fakePublisherChannel) notifyReturn(receiver chan amqp.Return) <-chan amqp.Return {
	c.returns = receiver
	return receiver
}

func (c *fakePublisherChannel) publishWithDeferredConfirmWithContext(
	_ context.Context,
	_ string,
	_ string,
	_ bool,
	_ bool,
	message amqp.Publishing,
) (publisherConfirmation, error) {
	index := len(c.messages)
	if index == c.publishErrAt {
		return nil, errors.New("publish failed")
	}

	c.messages = append(c.messages, message)
	if c.returnAt[index] {
		c.returns <- amqp.Return{
			ReplyCode:  312,
			ReplyText:  "NO_ROUTE",
			Exchange:   "transactions",
			RoutingKey: "transaction.created",
			MessageId:  message.MessageId,
		}
	}

	return fakeConfirmation{
		ack: c.acks[index],
		before: func() {
			c.waited++
			if len(c.messages) != expectedPublishedCount(len(c.acks), c.publishErrAt) {
				panic("confirmation waited before all publish attempts completed")
			}
		},
	}, nil
}

func expectedPublishedCount(payloadCount, publishErrAt int) int {
	if publishErrAt >= 0 && publishErrAt < payloadCount {
		return publishErrAt
	}
	return payloadCount
}

func TestPublishBatchPublishesBeforeWaitingForConfirmations(t *testing.T) {
	t.Parallel()

	channel := &fakePublisherChannel{
		publishErrAt: -1,
		acks:         []bool{true, true, true},
		returnAt:     make(map[int]bool),
	}
	publisher, err := newRabbitMQPublisher(channel)
	if err != nil {
		t.Fatalf("newRabbitMQPublisher() error = %v", err)
	}

	confirmed, err := publisher.PublishBatch(
		context.Background(),
		"transactions",
		"transaction.created",
		[][]byte{[]byte("one"), []byte("two"), []byte("three")},
	)
	if err != nil {
		t.Fatalf("PublishBatch() error = %v", err)
	}
	if !reflect.DeepEqual(confirmed, []bool{true, true, true}) {
		t.Fatalf("PublishBatch() confirmations = %v", confirmed)
	}
	if channel.waited != 3 {
		t.Fatalf("confirmation waits = %d, want 3", channel.waited)
	}
}

func TestPublishBatchCorrelatesReturnedAndNackedMessages(t *testing.T) {
	t.Parallel()

	channel := &fakePublisherChannel{
		publishErrAt: -1,
		acks:         []bool{true, true, false},
		returnAt:     map[int]bool{1: true},
	}
	publisher, err := newRabbitMQPublisher(channel)
	if err != nil {
		t.Fatalf("newRabbitMQPublisher() error = %v", err)
	}

	confirmed, err := publisher.PublishBatch(
		context.Background(),
		"transactions",
		"transaction.created",
		[][]byte{[]byte("one"), []byte("two"), []byte("three")},
	)
	if err == nil {
		t.Fatal("PublishBatch() error = nil, want return and nack errors")
	}
	if !reflect.DeepEqual(confirmed, []bool{true, false, false}) {
		t.Fatalf("PublishBatch() confirmations = %v, want [true false false]", confirmed)
	}
}

func TestPublishBatchPreservesConfirmationsBeforePublishFailure(t *testing.T) {
	t.Parallel()

	channel := &fakePublisherChannel{
		publishErrAt: 2,
		acks:         []bool{true, true, true},
		returnAt:     make(map[int]bool),
	}
	publisher, err := newRabbitMQPublisher(channel)
	if err != nil {
		t.Fatalf("newRabbitMQPublisher() error = %v", err)
	}

	confirmed, err := publisher.PublishBatch(
		context.Background(),
		"transactions",
		"transaction.created",
		[][]byte{[]byte("one"), []byte("two"), []byte("three")},
	)
	if err == nil {
		t.Fatal("PublishBatch() error = nil, want publish error")
	}
	if !reflect.DeepEqual(confirmed, []bool{true, true, false}) {
		t.Fatalf("PublishBatch() confirmations = %v, want [true true false]", confirmed)
	}
}
