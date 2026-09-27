package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"os"
	"strconv"
	"strings"
	"time"

	"tcc/internal/domain"

	"github.com/lib/pq"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

const (
	defaultAccountCount           = 10_000
	defaultTransactionsPerAccount = 100
	postgresAccountBatchSize      = 100
	mongoAccountBatchSize         = 100
	recentTransactionsLimit       = 100
)

var fixtureBaseTime = time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)

type config struct {
	scenario               string
	accountCount           int
	transactionsPerAccount int
	postgresDSN            string
	mongoURI               string
	mongoDatabase          string
}

func main() {
	configuration, err := loadConfig()
	if err != nil {
		log.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Hour)
	defer cancel()

	if err := seedPostgres(ctx, configuration); err != nil {
		log.Fatalf("seed PostgreSQL: %v", err)
	}
	if configuration.scenario == "polyglot" {
		if err := seedMongoDB(ctx, configuration); err != nil {
			log.Fatalf("seed MongoDB: %v", err)
		}
	}

	log.Printf(
		"fixture ready: scenario=%s accounts=%d transactions_per_account=%d total=%d",
		configuration.scenario,
		configuration.accountCount,
		configuration.transactionsPerAccount,
		configuration.accountCount*configuration.transactionsPerAccount,
	)
}

func loadConfig() (config, error) {
	scenario := strings.TrimSpace(os.Getenv("SCENARIO"))
	if scenario != "relational" && scenario != "polyglot" {
		return config{}, fmt.Errorf("SCENARIO must be relational or polyglot")
	}

	accountCount, err := positiveEnvironmentInt("ACCOUNT_COUNT", defaultAccountCount)
	if err != nil {
		return config{}, err
	}
	transactionsPerAccount, err := positiveEnvironmentInt(
		"TRANSACTIONS_PER_ACCOUNT",
		defaultTransactionsPerAccount,
	)
	if err != nil {
		return config{}, err
	}

	postgresDSN, err := requiredEnvironment("POSTGRES_DSN")
	if err != nil {
		return config{}, err
	}

	configuration := config{
		scenario:               scenario,
		accountCount:           accountCount,
		transactionsPerAccount: transactionsPerAccount,
		postgresDSN:            postgresDSN,
		mongoURI:               strings.TrimSpace(os.Getenv("MONGO_URI")),
		mongoDatabase:          environmentOrDefault("MONGO_DATABASE", "tcc"),
	}
	if scenario == "polyglot" && configuration.mongoURI == "" {
		return config{}, fmt.Errorf("MONGO_URI is required for the polyglot scenario")
	}

	return configuration, nil
}

func seedPostgres(ctx context.Context, configuration config) (err error) {
	db, err := sql.Open("postgres", configuration.postgresDSN)
	if err != nil {
		return fmt.Errorf("open PostgreSQL: %w", err)
	}
	defer func() {
		if closeErr := db.Close(); closeErr != nil {
			err = errors.Join(err, fmt.Errorf("close PostgreSQL: %w", closeErr))
		}
	}()

	if err := db.PingContext(ctx); err != nil {
		return fmt.Errorf("ping PostgreSQL: %w", err)
	}

	if _, err := db.ExecContext(ctx, `
		TRUNCATE TABLE outbox_events, transactions;
		DROP INDEX IF EXISTS idx_transactions_account;
		DROP INDEX IF EXISTS idx_transactions_account_created_at;
	`); err != nil {
		return fmt.Errorf("prepare PostgreSQL fixture: %w", err)
	}

	for firstAccount := 0; firstAccount < configuration.accountCount; firstAccount += postgresAccountBatchSize {
		lastAccount := min(firstAccount+postgresAccountBatchSize, configuration.accountCount)
		if err := copyPostgresBatch(ctx, db, configuration, firstAccount, lastAccount); err != nil {
			return err
		}
		if lastAccount%1000 == 0 || lastAccount == configuration.accountCount {
			log.Printf("PostgreSQL fixture: %d/%d accounts", lastAccount, configuration.accountCount)
		}
	}

	if _, err := db.ExecContext(ctx, `
		CREATE INDEX idx_transactions_account ON transactions(account_id);
		CREATE INDEX idx_transactions_account_created_at
			ON transactions(account_id, created_at DESC);
		ANALYZE transactions;
	`); err != nil {
		return fmt.Errorf("finalize PostgreSQL fixture: %w", err)
	}

	return nil
}

func copyPostgresBatch(
	ctx context.Context,
	db *sql.DB,
	configuration config,
	firstAccount int,
	lastAccount int,
) (err error) {
	dbTx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin PostgreSQL fixture batch: %w", err)
	}
	defer func() {
		rollbackErr := dbTx.Rollback()
		if rollbackErr != nil && !errors.Is(rollbackErr, sql.ErrTxDone) {
			err = errors.Join(err, fmt.Errorf("rollback PostgreSQL fixture batch: %w", rollbackErr))
		}
	}()

	statement, err := dbTx.PrepareContext(ctx, pq.CopyIn(
		"transactions",
		"id",
		"account_id",
		"amount",
		"operation",
		"status",
		"description",
		"metadata",
		"created_at",
	))
	if err != nil {
		return fmt.Errorf("prepare PostgreSQL COPY: %w", err)
	}
	statementClosed := false
	defer func() {
		if statementClosed {
			return
		}
		if closeErr := statement.Close(); closeErr != nil {
			err = errors.Join(err, fmt.Errorf("close PostgreSQL COPY after failure: %w", closeErr))
		}
	}()

	for accountIndex := firstAccount; accountIndex < lastAccount; accountIndex++ {
		for transactionIndex := 0; transactionIndex < configuration.transactionsPerAccount; transactionIndex++ {
			transaction := deterministicTransaction(accountIndex, transactionIndex)
			if _, err = statement.ExecContext(
				ctx,
				transaction.ID,
				transaction.AccountID,
				transaction.Amount,
				transaction.Operation,
				transaction.Status,
				transaction.Description,
				`{"source":"benchmark_fixture"}`,
				transaction.CreatedAt,
			); err != nil {
				return fmt.Errorf("copy PostgreSQL transaction %q: %w", transaction.ID, err)
			}
		}
	}

	if _, err = statement.ExecContext(ctx); err != nil {
		return fmt.Errorf("flush PostgreSQL COPY: %w", err)
	}
	if err = statement.Close(); err != nil {
		return fmt.Errorf("close PostgreSQL COPY: %w", err)
	}
	statementClosed = true
	if err = dbTx.Commit(); err != nil {
		return fmt.Errorf("commit PostgreSQL fixture batch: %w", err)
	}

	return nil
}

func seedMongoDB(ctx context.Context, configuration config) (err error) {
	client, err := mongo.Connect(ctx, options.Client().ApplyURI(configuration.mongoURI))
	if err != nil {
		return fmt.Errorf("connect MongoDB: %w", err)
	}
	defer func() {
		disconnectCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if disconnectErr := client.Disconnect(disconnectCtx); disconnectErr != nil {
			err = errors.Join(err, fmt.Errorf("disconnect MongoDB: %w", disconnectErr))
		}
	}()

	collection := client.Database(configuration.mongoDatabase).Collection("account_statements")
	if err := collection.Drop(ctx); err != nil {
		return fmt.Errorf("drop MongoDB fixture collection: %w", err)
	}

	if _, err := collection.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: bson.D{{Key: "account_id", Value: 1}},
		Options: options.Index().
			SetName("account_id_unique").
			SetUnique(true),
	}); err != nil {
		return fmt.Errorf("create MongoDB account index: %w", err)
	}

	models := make([]mongo.WriteModel, 0, mongoAccountBatchSize)
	for accountIndex := 0; accountIndex < configuration.accountCount; accountIndex++ {
		document := accountStatementFixture(accountIndex, configuration.transactionsPerAccount)
		models = append(models, mongo.NewInsertOneModel().SetDocument(document))

		if len(models) == cap(models) || accountIndex+1 == configuration.accountCount {
			if _, err := collection.BulkWrite(ctx, models, options.BulkWrite().SetOrdered(false)); err != nil {
				return fmt.Errorf("write MongoDB fixture batch: %w", err)
			}
			models = models[:0]
		}

		if (accountIndex+1)%1000 == 0 || accountIndex+1 == configuration.accountCount {
			log.Printf("MongoDB fixture: %d/%d accounts", accountIndex+1, configuration.accountCount)
		}
	}

	return nil
}

func accountStatementFixture(accountIndex int, transactionCount int) bson.M {
	processedIDs := make([]string, 0, transactionCount)
	recentCapacity := min(transactionCount, recentTransactionsLimit)
	recentTransactions := make([]domain.Transaction, 0, recentCapacity)
	var balance int64

	for transactionIndex := 0; transactionIndex < transactionCount; transactionIndex++ {
		transaction := deterministicTransaction(accountIndex, transactionIndex)
		processedIDs = append(processedIDs, transaction.ID)
		if transaction.Operation == "DEBIT" {
			balance -= transaction.Amount
		} else {
			balance += transaction.Amount
		}
		if transactionIndex >= transactionCount-recentCapacity {
			recentTransactions = append(recentTransactions, transaction)
		}
	}

	for left, right := 0, len(recentTransactions)-1; left < right; left, right = left+1, right-1 {
		recentTransactions[left], recentTransactions[right] = recentTransactions[right], recentTransactions[left]
	}

	accountID := fmt.Sprintf("acc_%d", accountIndex)
	return bson.M{
		"_id":                       accountID,
		"account_id":                accountID,
		"current_balance":           balance,
		"recent_transactions":       recentTransactions,
		"processed_transaction_ids": processedIDs,
		"transaction_count":         int64(transactionCount),
	}
}

func deterministicTransaction(accountIndex int, transactionIndex int) domain.Transaction {
	operation := "CREDIT"
	if transactionIndex%2 == 1 {
		operation = "DEBIT"
	}

	return domain.Transaction{
		ID:          fmt.Sprintf("seed-%05d-%05d", accountIndex, transactionIndex),
		AccountID:   fmt.Sprintf("acc_%d", accountIndex),
		Amount:      int64(1000 + transactionIndex%50_000),
		Operation:   operation,
		Status:      "COMPLETED",
		Description: "Deterministic benchmark fixture",
		Metadata:    map[string]interface{}{"source": "benchmark_fixture"},
		CreatedAt:   fixtureBaseTime.Add(time.Duration(transactionIndex) * time.Second),
	}
}

func requiredEnvironment(name string) (string, error) {
	value := strings.TrimSpace(os.Getenv(name))
	if value == "" {
		return "", fmt.Errorf("environment variable %s is required", name)
	}
	return value, nil
}

func environmentOrDefault(name string, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(name)); value != "" {
		return value
	}
	return fallback
}

func positiveEnvironmentInt(name string, fallback int) (int, error) {
	value := strings.TrimSpace(os.Getenv(name))
	if value == "" {
		return fallback, nil
	}

	parsed, err := strconv.Atoi(value)
	if err != nil {
		return 0, fmt.Errorf("parse environment variable %s: %w", name, err)
	}
	if parsed <= 0 {
		return 0, fmt.Errorf("environment variable %s must be positive", name)
	}
	return parsed, nil
}
