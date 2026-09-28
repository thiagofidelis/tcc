package worker

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"
)

type fakeOutboxStore struct {
	batches   [][]outboxEvent
	loadCalls int
	marked    [][]string
	loadErr   error
	markErr   error
}

func (s *fakeOutboxStore) loadPending(_ context.Context, limit int) ([]outboxEvent, error) {
	if limit != outboxBatchSize {
		return nil, fmt.Errorf("limit = %d, want %d", limit, outboxBatchSize)
	}
	if s.loadErr != nil {
		return nil, s.loadErr
	}
	if s.loadCalls >= len(s.batches) {
		s.loadCalls++
		return []outboxEvent{}, nil
	}

	batch := s.batches[s.loadCalls]
	s.loadCalls++
	return batch, nil
}

func (s *fakeOutboxStore) markPublished(_ context.Context, eventIDs []string) error {
	ids := append(make([]string, 0, len(eventIDs)), eventIDs...)
	s.marked = append(s.marked, ids)
	return s.markErr
}

type fakeBatchPublisher struct {
	results  [][]bool
	errors   []error
	calls    int
	payloads [][][]byte
}

func (p *fakeBatchPublisher) PublishBatch(
	_ context.Context,
	exchange string,
	routingKey string,
	payloads [][]byte,
) ([]bool, error) {
	if exchange != outboxExchange || routingKey != outboxRoutingKey {
		return nil, fmt.Errorf("unexpected route %s/%s", exchange, routingKey)
	}

	copiedPayloads := make([][]byte, 0, len(payloads))
	for _, payload := range payloads {
		copiedPayloads = append(copiedPayloads, append([]byte(nil), payload...))
	}
	p.payloads = append(p.payloads, copiedPayloads)

	call := p.calls
	p.calls++
	var err error
	if call < len(p.errors) {
		err = p.errors[call]
	}
	return p.results[call], err
}

func TestDrainPendingEventsContinuesWhileBatchIsFull(t *testing.T) {
	t.Parallel()

	store := &fakeOutboxStore{
		batches: [][]outboxEvent{
			makeOutboxEvents(0, outboxBatchSize),
			makeOutboxEvents(outboxBatchSize, 25),
		},
	}
	publisher := &fakeBatchPublisher{
		results: [][]bool{
			makeConfirmations(outboxBatchSize, true),
			makeConfirmations(25, true),
		},
	}
	relay := newOutboxRelay(store, publisher)

	if err := relay.drainPendingEvents(context.Background()); err != nil {
		t.Fatalf("drainPendingEvents() error = %v", err)
	}
	if publisher.calls != 2 {
		t.Fatalf("publisher calls = %d, want 2", publisher.calls)
	}
	if store.loadCalls != 2 {
		t.Fatalf("store load calls = %d, want 2", store.loadCalls)
	}
	if len(store.marked) != 2 || len(store.marked[0]) != outboxBatchSize || len(store.marked[1]) != 25 {
		t.Fatalf("marked batches = [%d, %d], want [100, 25]", len(store.marked[0]), len(store.marked[1]))
	}
}

func TestProcessPendingEventsMarksOnlyConfirmedEvents(t *testing.T) {
	t.Parallel()

	store := &fakeOutboxStore{batches: [][]outboxEvent{makeOutboxEvents(0, 3)}}
	publisher := &fakeBatchPublisher{
		results: [][]bool{{true, false, true}},
		errors:  []error{errors.New("message 1 was nacked")},
	}
	relay := newOutboxRelay(store, publisher)

	processed, err := relay.processPendingEvents(context.Background())
	if err == nil {
		t.Fatal("processPendingEvents() error = nil, want publisher error")
	}
	if processed != 3 {
		t.Fatalf("processed = %d, want 3", processed)
	}
	wantMarked := [][]string{{"event-000", "event-002"}}
	if !reflect.DeepEqual(store.marked, wantMarked) {
		t.Fatalf("marked event IDs = %v, want %v", store.marked, wantMarked)
	}
}

func TestProcessPendingEventsRejectsMismatchedConfirmationResults(t *testing.T) {
	t.Parallel()

	store := &fakeOutboxStore{batches: [][]outboxEvent{makeOutboxEvents(0, 3)}}
	publisher := &fakeBatchPublisher{results: [][]bool{{true, true}}}
	relay := newOutboxRelay(store, publisher)

	processed, err := relay.processPendingEvents(context.Background())
	if err == nil {
		t.Fatal("processPendingEvents() error = nil, want result length error")
	}
	if processed != 3 {
		t.Fatalf("processed = %d, want 3", processed)
	}
	if len(store.marked) != 0 {
		t.Fatalf("marked batches = %v, want none", store.marked)
	}
}

func makeOutboxEvents(start, count int) []outboxEvent {
	events := make([]outboxEvent, 0, count)
	for offset := 0; offset < count; offset++ {
		index := start + offset
		events = append(events, outboxEvent{
			id:      fmt.Sprintf("event-%03d", index),
			payload: []byte(fmt.Sprintf(`{"id":%d}`, index)),
		})
	}
	return events
}

func makeConfirmations(count int, confirmed bool) []bool {
	confirmations := make([]bool, count)
	for index := range confirmations {
		confirmations[index] = confirmed
	}
	return confirmations
}
