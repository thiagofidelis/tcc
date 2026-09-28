package repository

import (
	"context"
	"errors"
	"fmt"

	"tcc/internal/domain"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

const accountStatementsCollection = "account_statements"

const recentTransactionsLimit = 100

// MongoReadRepository maintains the account statement read model.
type MongoReadRepository struct {
	collection accountStatementCollection
}

type accountStatementCollection interface {
	UpdateOne(ctx context.Context, filter interface{}, update interface{}, opts ...*options.UpdateOptions) (*mongo.UpdateResult, error)
	FindOne(ctx context.Context, filter interface{}, opts ...*options.FindOneOptions) *mongo.SingleResult
}

// NewMongoReadRepository creates a read repository backed by MongoDB.
func NewMongoReadRepository(db *mongo.Database) *MongoReadRepository {
	return newMongoReadRepository(db.Collection(accountStatementsCollection))
}

func newMongoReadRepository(collection accountStatementCollection) *MongoReadRepository {
	return &MongoReadRepository{collection: collection}
}

// UpdateAccountStatement applies a transaction exactly once to an account.
func (r *MongoReadRepository) UpdateAccountStatement(ctx context.Context, transaction domain.Transaction) error {
	balanceDelta, err := transactionBalanceDelta(transaction)
	if err != nil {
		return err
	}

	filter, update := buildAccountStatementUpdate(transaction, balanceDelta)
	updateOptions := options.Update().SetUpsert(true)

	for attempt := 0; attempt < 2; attempt++ {
		_, err = r.collection.UpdateOne(ctx, filter, update, updateOptions)
		if err == nil {
			return nil
		}
		if !mongo.IsDuplicateKeyError(err) {
			return fmt.Errorf("update account statement: %w", err)
		}

		processed, lookupErr := r.transactionAlreadyProcessed(ctx, transaction.AccountID, transaction.ID)
		if lookupErr != nil {
			return errors.Join(
				fmt.Errorf("update account statement: %w", err),
				lookupErr,
			)
		}
		if processed {
			return nil
		}
	}

	return fmt.Errorf("update account statement after concurrent upsert: %w", err)
}

func (r *MongoReadRepository) transactionAlreadyProcessed(ctx context.Context, accountID, transactionID string) (bool, error) {
	filter := bson.M{
		"_id":                       accountID,
		"account_id":                accountID,
		"processed_transaction_ids": transactionID,
	}
	projection := options.FindOne().SetProjection(bson.M{"_id": 1})

	err := r.collection.FindOne(ctx, filter, projection).Err()
	if err == nil {
		return true, nil
	}
	if errors.Is(err, mongo.ErrNoDocuments) {
		return false, nil
	}

	return false, fmt.Errorf("check whether transaction was already processed: %w", err)
}

func buildAccountStatementUpdate(transaction domain.Transaction, balanceDelta int64) (bson.M, bson.M) {
	filter := bson.M{
		"_id":                       transaction.AccountID,
		"account_id":                transaction.AccountID,
		"processed_transaction_ids": bson.M{"$ne": transaction.ID},
	}
	update := bson.M{
		"$setOnInsert": bson.M{"account_id": transaction.AccountID},
		"$inc": bson.M{
			"current_balance":   balanceDelta,
			"transaction_count": int64(1),
		},
		"$addToSet": bson.M{"processed_transaction_ids": transaction.ID},
		"$push": bson.M{
			"recent_transactions": bson.M{
				"$each": bson.A{transaction},
				"$sort": bson.D{
					{Key: "created_at", Value: -1},
					{Key: "id", Value: -1},
				},
				"$slice": recentTransactionsLimit,
			},
		},
	}

	return filter, update
}

func transactionBalanceDelta(transaction domain.Transaction) (int64, error) {
	switch transaction.Operation {
	case "CREDIT":
		return transaction.Amount, nil
	case "DEBIT":
		return -transaction.Amount, nil
	default:
		return 0, fmt.Errorf("calculate account balance: unsupported operation %q", transaction.Operation)
	}
}
