package repository

import (
	"context"
	"fmt"
	"math/rand"
	"reflect"
	"sort"
	"sync"
	"testing"
	"time"

	"tcc/internal/domain"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

func TestTransactionBalanceDelta(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		operation string
		want      int64
		wantErr   bool
	}{
		{name: "credit", operation: "CREDIT", want: 1250},
		{name: "debit", operation: "DEBIT", want: -1250},
		{name: "unsupported", operation: "TRANSFER", wantErr: true},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			got, err := transactionBalanceDelta(domain.Transaction{Amount: 1250, Operation: test.operation})
			if (err != nil) != test.wantErr {
				t.Fatalf("transactionBalanceDelta() error = %v, wantErr %v", err, test.wantErr)
			}
			if got != test.want {
				t.Fatalf("transactionBalanceDelta() = %d, want %d", got, test.want)
			}
		})
	}
}

func TestBuildAccountStatementUpdate(t *testing.T) {
	t.Parallel()

	transaction := domain.Transaction{
		ID:        "tx-1",
		AccountID: "acc-1",
		Amount:    500,
		Operation: "CREDIT",
		CreatedAt: time.Date(2026, time.September, 27, 12, 0, 0, 0, time.UTC),
	}

	filter, update := buildAccountStatementUpdate(transaction, transaction.Amount)
	processedFilter := filter["processed_transaction_ids"].(bson.M)
	if processedFilter["$ne"] != transaction.ID {
		t.Fatalf("idempotency filter = %#v, want transaction ID %q", processedFilter, transaction.ID)
	}

	inc := update["$inc"].(bson.M)
	if inc["current_balance"] != transaction.Amount || inc["transaction_count"] != int64(1) {
		t.Fatalf("increment update = %#v", inc)
	}

	addToSet := update["$addToSet"].(bson.M)
	if addToSet["processed_transaction_ids"] != transaction.ID {
		t.Fatalf("deduplication update = %#v", addToSet)
	}

	push := update["$push"].(bson.M)["recent_transactions"].(bson.M)
	if push["$slice"] != recentTransactionsLimit {
		t.Fatalf("recent transaction limit = %v, want %d", push["$slice"], recentTransactionsLimit)
	}
	sortFields := push["$sort"].(bson.D)
	wantSort := bson.D{{Key: "created_at", Value: -1}, {Key: "id", Value: -1}}
	if !reflect.DeepEqual(sortFields, wantSort) {
		t.Fatalf("recent transaction sort = %#v, want %#v", sortFields, wantSort)
	}
}

type accountStatementState struct {
	balance   int64
	count     int64
	processed map[string]struct{}
	recent    []domain.Transaction
}

type fakeAccountStatementCollection struct {
	mu    sync.Mutex
	state accountStatementState
}

func newFakeAccountStatementCollection() *fakeAccountStatementCollection {
	return &fakeAccountStatementCollection{
		state: accountStatementState{
			processed: make(map[string]struct{}),
			recent:    make([]domain.Transaction, 0, recentTransactionsLimit),
		},
	}
}

func (c *fakeAccountStatementCollection) UpdateOne(
	_ context.Context,
	_ interface{},
	update interface{},
	_ ...*options.UpdateOptions,
) (*mongo.UpdateResult, error) {
	updateDocument, ok := update.(bson.M)
	if !ok {
		return nil, fmt.Errorf("unexpected update type %T", update)
	}
	push := updateDocument["$push"].(bson.M)["recent_transactions"].(bson.M)
	transaction := push["$each"].(bson.A)[0].(domain.Transaction)
	inc := updateDocument["$inc"].(bson.M)

	c.mu.Lock()
	defer c.mu.Unlock()

	if _, exists := c.state.processed[transaction.ID]; exists {
		return &mongo.UpdateResult{MatchedCount: 0}, nil
	}

	c.state.processed[transaction.ID] = struct{}{}
	c.state.balance += inc["current_balance"].(int64)
	c.state.count += inc["transaction_count"].(int64)
	c.state.recent = append(c.state.recent, transaction)
	sort.Slice(c.state.recent, func(left, right int) bool {
		if c.state.recent[left].CreatedAt.Equal(c.state.recent[right].CreatedAt) {
			return c.state.recent[left].ID > c.state.recent[right].ID
		}
		return c.state.recent[left].CreatedAt.After(c.state.recent[right].CreatedAt)
	})
	if len(c.state.recent) > recentTransactionsLimit {
		c.state.recent = c.state.recent[:recentTransactionsLimit]
	}

	return &mongo.UpdateResult{MatchedCount: 1, ModifiedCount: 1}, nil
}

func (c *fakeAccountStatementCollection) FindOne(
	_ context.Context,
	_ interface{},
	_ ...*options.FindOneOptions,
) *mongo.SingleResult {
	return mongo.NewSingleResultFromDocument(bson.M{}, mongo.ErrNoDocuments, nil)
}

func (c *fakeAccountStatementCollection) snapshot() accountStatementState {
	c.mu.Lock()
	defer c.mu.Unlock()

	processed := make(map[string]struct{}, len(c.state.processed))
	for id := range c.state.processed {
		processed[id] = struct{}{}
	}
	recent := append(make([]domain.Transaction, 0, len(c.state.recent)), c.state.recent...)

	return accountStatementState{
		balance:   c.state.balance,
		count:     c.state.count,
		processed: processed,
		recent:    recent,
	}
}

func TestUpdateAccountStatementIsOrderIndependentAndIdempotent(t *testing.T) {
	t.Parallel()

	transactions := makeTestTransactions(150)
	expected := applyTransactions(t, transactions, false)

	reversed := append(make([]domain.Transaction, 0, len(transactions)), transactions...)
	for left, right := 0, len(reversed)-1; left < right; left, right = left+1, right-1 {
		reversed[left], reversed[right] = reversed[right], reversed[left]
	}

	randomized := append(make([]domain.Transaction, 0, len(transactions)), transactions...)
	rand.New(rand.NewSource(42)).Shuffle(len(randomized), func(left, right int) {
		randomized[left], randomized[right] = randomized[right], randomized[left]
	})

	duplicated := append(make([]domain.Transaction, 0, len(transactions)+50), transactions...)
	duplicated = append(duplicated, transactions[:50]...)

	tests := []struct {
		name         string
		transactions []domain.Transaction
		concurrent   bool
	}{
		{name: "original order", transactions: transactions},
		{name: "reverse order", transactions: reversed},
		{name: "random order", transactions: randomized},
		{name: "duplicated events", transactions: duplicated},
		{name: "concurrent duplicated events", transactions: duplicated, concurrent: true},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			actual := applyTransactions(t, test.transactions, test.concurrent)
			assertEquivalentStatement(t, actual, expected)
		})
	}
}

func makeTestTransactions(count int) []domain.Transaction {
	transactions := make([]domain.Transaction, 0, count)
	baseTime := time.Date(2026, time.September, 27, 12, 0, 0, 0, time.UTC)
	for index := 0; index < count; index++ {
		operation := "CREDIT"
		if index%3 == 0 {
			operation = "DEBIT"
		}
		transactions = append(transactions, domain.Transaction{
			ID:        fmt.Sprintf("tx-%03d", index),
			AccountID: "acc-order-test",
			Amount:    int64(index + 1),
			Operation: operation,
			CreatedAt: baseTime.Add(time.Duration(index/2) * time.Second),
		})
	}
	return transactions
}

func applyTransactions(t *testing.T, transactions []domain.Transaction, concurrent bool) accountStatementState {
	t.Helper()

	collection := newFakeAccountStatementCollection()
	repository := newMongoReadRepository(collection)
	if !concurrent {
		for _, transaction := range transactions {
			if err := repository.UpdateAccountStatement(context.Background(), transaction); err != nil {
				t.Fatalf("UpdateAccountStatement() error = %v", err)
			}
		}
		return collection.snapshot()
	}

	var wg sync.WaitGroup
	errorsC := make(chan error, len(transactions))
	for _, transaction := range transactions {
		wg.Add(1)
		go func(transaction domain.Transaction) {
			defer wg.Done()
			if err := repository.UpdateAccountStatement(context.Background(), transaction); err != nil {
				errorsC <- err
			}
		}(transaction)
	}
	wg.Wait()
	close(errorsC)
	for err := range errorsC {
		t.Errorf("UpdateAccountStatement() concurrent error = %v", err)
	}

	return collection.snapshot()
}

func assertEquivalentStatement(t *testing.T, actual, expected accountStatementState) {
	t.Helper()

	if actual.balance != expected.balance {
		t.Errorf("balance = %d, want %d", actual.balance, expected.balance)
	}
	if actual.count != expected.count {
		t.Errorf("transaction count = %d, want %d", actual.count, expected.count)
	}
	if !reflect.DeepEqual(actual.processed, expected.processed) {
		t.Errorf("processed transaction IDs differ")
	}

	actualIDs := make([]string, 0, len(actual.recent))
	for _, transaction := range actual.recent {
		actualIDs = append(actualIDs, transaction.ID)
	}
	expectedIDs := make([]string, 0, len(expected.recent))
	for _, transaction := range expected.recent {
		expectedIDs = append(expectedIDs, transaction.ID)
	}
	if !reflect.DeepEqual(actualIDs, expectedIDs) {
		t.Errorf("recent transaction IDs = %v, want %v", actualIDs, expectedIDs)
	}
}
