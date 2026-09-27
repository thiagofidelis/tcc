package main

import (
	"testing"

	"tcc/internal/domain"
)

func TestDeterministicTransaction(t *testing.T) {
	t.Parallel()

	first := deterministicTransaction(42, 7)
	second := deterministicTransaction(42, 7)
	if first.ID != second.ID || first.CreatedAt != second.CreatedAt {
		t.Fatalf("fixture transaction is not deterministic: first=%#v second=%#v", first, second)
	}
	if first.AccountID != "acc_42" || first.Operation != "DEBIT" {
		t.Fatalf("unexpected deterministic transaction: %#v", first)
	}
}

func TestAccountStatementFixture(t *testing.T) {
	t.Parallel()

	document := accountStatementFixture(3, 150)
	recent := document["recent_transactions"].([]domain.Transaction)
	processed := document["processed_transaction_ids"].([]string)

	if len(recent) != recentTransactionsLimit {
		t.Fatalf("recent transaction count = %d, want %d", len(recent), recentTransactionsLimit)
	}
	if len(processed) != 150 {
		t.Fatalf("processed transaction count = %d, want 150", len(processed))
	}
	if recent[0].ID != "seed-00003-00149" || recent[len(recent)-1].ID != "seed-00003-00050" {
		t.Fatalf("recent transactions are not newest-first: first=%q last=%q", recent[0].ID, recent[len(recent)-1].ID)
	}
	if document["transaction_count"] != int64(150) {
		t.Fatalf("transaction_count = %v, want 150", document["transaction_count"])
	}
}
