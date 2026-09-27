package domain

import (
	"context"
	"time"
)

// Transaction represents a financial ledger entry.
type Transaction struct {
	ID          string                 `json:"id" bson:"id"`
	AccountID   string                 `json:"account_id" bson:"account_id"`
	Amount      int64                  `json:"amount" bson:"amount"`
	Operation   string                 `json:"operation" bson:"operation"`
	Status      string                 `json:"status" bson:"status"`
	Description string                 `json:"description" bson:"description"`
	Metadata    map[string]interface{} `json:"metadata" bson:"metadata"`
	CreatedAt   time.Time              `json:"created_at" bson:"created_at"`
}

// TransactionRepository defines transaction persistence operations.
type TransactionRepository interface {
	Create(ctx context.Context, transaction Transaction) error
}
