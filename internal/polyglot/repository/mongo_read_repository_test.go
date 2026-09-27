package repository

import (
	"testing"
	"time"

	"tcc/internal/domain"

	"go.mongodb.org/mongo-driver/bson"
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
	if push["$sort"].(bson.M)["created_at"] != -1 {
		t.Fatalf("recent transaction sort = %#v", push["$sort"])
	}
}
