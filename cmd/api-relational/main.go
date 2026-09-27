package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	_ "net/http/pprof"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"tcc/internal/domain"
	"tcc/internal/infrastructure/database"
)

const (
	relationalDefaultAddress = ":8080"
	relationalShutdownTime   = 10 * time.Second
	statementTransactionCap  = 100

	insertRelationalTransactionQuery = `
		INSERT INTO transactions (
			id, account_id, amount, operation, status, description, metadata, created_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7::jsonb, $8)`

	selectAccountBalanceQuery = `
		SELECT COALESCE(SUM(
			CASE WHEN operation = 'DEBIT' THEN -amount ELSE amount END
		), 0)
		FROM transactions
		WHERE account_id = $1`

	selectAccountTransactionsQuery = `
		SELECT id, account_id, amount, operation, status, description, metadata, created_at
		FROM transactions
		WHERE account_id = $1
		ORDER BY created_at DESC
		LIMIT 100`
)

type relationalHandler struct {
	db *sql.DB
}

type accountStatement struct {
	AccountID          string               `json:"account_id"`
	CurrentBalance     int64                `json:"current_balance"`
	RecentTransactions []domain.Transaction `json:"recent_transactions"`
}

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, nil)))

	if err := run(); err != nil {
		slog.Error("api-relational stopped", slog.Any("error", err))
		os.Exit(1)
	}
}

func run() error {
	postgresDSN, err := requiredEnvironment("POSTGRES_DSN")
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	db, err := database.NewPostgresConnection(ctx, postgresDSN)
	if err != nil {
		return fmt.Errorf("initialize api-relational PostgreSQL: %w", err)
	}
	defer func() {
		if closeErr := db.Close(); closeErr != nil {
			slog.Error("failed to close PostgreSQL", slog.Any("error", closeErr))
		}
	}()

	handler := relationalHandler{db: db}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /transactions", handler.createTransaction)
	mux.HandleFunc("GET /accounts/{id}/statement", handler.getAccountStatement)
	mux.HandleFunc("GET /health", relationalHealthHandler(db))
	mux.HandleFunc("GET /debug/dbstats", databaseStatsHandler(db))
	mux.Handle("/debug/pprof/", http.DefaultServeMux)

	server := &http.Server{
		Addr:              environmentOrDefault("HTTP_ADDR", relationalDefaultAddress),
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	serverErrors := make(chan error, 1)
	var serverWG sync.WaitGroup
	serverWG.Add(1)
	go func() {
		defer serverWG.Done()
		serverErrors <- server.ListenAndServe()
	}()

	var serveErr error
	select {
	case <-ctx.Done():
		slog.Info("shutting down api-relational")
	case err := <-serverErrors:
		if !errors.Is(err, http.ErrServerClosed) {
			serveErr = fmt.Errorf("serve api-relational HTTP: %w", err)
		}
		stop()
	}

	shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), relationalShutdownTime)
	shutdownErr := server.Shutdown(shutdownCtx)
	cancelShutdown()
	if shutdownErr != nil {
		shutdownErr = fmt.Errorf("shutdown api-relational HTTP: %w", shutdownErr)
	}

	serverWG.Wait()
	return errors.Join(serveErr, shutdownErr)
}

func relationalHealthHandler(db *sql.DB) http.HandlerFunc {
	return func(response http.ResponseWriter, request *http.Request) {
		ctx, cancel := context.WithTimeout(request.Context(), time.Second)
		defer cancel()

		if err := db.PingContext(ctx); err != nil {
			slog.ErrorContext(ctx, "PostgreSQL readiness check failed", slog.Any("error", err))
			writeError(response, http.StatusServiceUnavailable, "service unavailable")
			return
		}

		writeJSON(response, http.StatusOK, map[string]string{"status": "ok"})
	}
}

func databaseStatsHandler(db *sql.DB) http.HandlerFunc {
	return func(response http.ResponseWriter, _ *http.Request) {
		writeJSON(response, http.StatusOK, database.NewPoolStats(db))
	}
}

func (h relationalHandler) createTransaction(response http.ResponseWriter, request *http.Request) {
	request.Body = http.MaxBytesReader(response, request.Body, 1<<20)

	var transaction domain.Transaction
	decoder := json.NewDecoder(request.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&transaction); err != nil {
		writeError(response, http.StatusBadRequest, "invalid JSON payload")
		return
	}

	transaction.AccountID = strings.TrimSpace(transaction.AccountID)
	transaction.Operation = strings.ToUpper(strings.TrimSpace(transaction.Operation))
	if transaction.AccountID == "" || transaction.Amount <= 0 ||
		(transaction.Operation != "CREDIT" && transaction.Operation != "DEBIT") {
		writeError(response, http.StatusBadRequest, "invalid transaction")
		return
	}

	transactionID, err := newUUID()
	if err != nil {
		slog.ErrorContext(request.Context(), "failed to generate transaction ID", slog.Any("error", err))
		writeError(response, http.StatusInternalServerError, "internal server error")
		return
	}
	transaction.ID = transactionID
	transaction.Status = "COMPLETED"
	transaction.CreatedAt = time.Now().UTC()

	metadata, err := json.Marshal(transaction.Metadata)
	if err != nil {
		slog.ErrorContext(request.Context(), "failed to encode transaction metadata", slog.Any("error", err))
		writeError(response, http.StatusBadRequest, "invalid transaction metadata")
		return
	}

	if _, err := h.db.ExecContext(
		request.Context(),
		insertRelationalTransactionQuery,
		transaction.ID,
		transaction.AccountID,
		transaction.Amount,
		transaction.Operation,
		transaction.Status,
		transaction.Description,
		metadata,
		transaction.CreatedAt,
	); err != nil {
		slog.ErrorContext(
			request.Context(),
			"failed to insert relational transaction",
			slog.String("transaction_id", transaction.ID),
			slog.String("account_id", transaction.AccountID),
			slog.Any("error", err),
		)
		writeError(response, http.StatusInternalServerError, "failed to create transaction")
		return
	}

	writeJSON(response, http.StatusCreated, transaction)
}

func (h relationalHandler) getAccountStatement(response http.ResponseWriter, request *http.Request) {
	accountID := strings.TrimSpace(request.PathValue("id"))
	if accountID == "" {
		writeError(response, http.StatusBadRequest, "account ID is required")
		return
	}

	statement, err := h.loadAccountStatement(request.Context(), accountID)
	if err != nil {
		slog.ErrorContext(
			request.Context(),
			"failed to load relational account statement",
			slog.String("account_id", accountID),
			slog.Any("error", err),
		)
		writeError(response, http.StatusInternalServerError, "failed to read account statement")
		return
	}

	writeJSON(response, http.StatusOK, statement)
}

func (h relationalHandler) loadAccountStatement(ctx context.Context, accountID string) (statement accountStatement, err error) {
	statement = accountStatement{
		AccountID:          accountID,
		RecentTransactions: make([]domain.Transaction, 0, statementTransactionCap),
	}

	if err := h.db.QueryRowContext(ctx, selectAccountBalanceQuery, accountID).Scan(&statement.CurrentBalance); err != nil {
		return accountStatement{}, fmt.Errorf("query account balance: %w", err)
	}

	rows, err := h.db.QueryContext(ctx, selectAccountTransactionsQuery, accountID)
	if err != nil {
		return accountStatement{}, fmt.Errorf("query account transactions: %w", err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			wrappedCloseErr := fmt.Errorf("close account transaction rows: %w", closeErr)
			if err == nil {
				err = wrappedCloseErr
				return
			}
			err = errors.Join(err, wrappedCloseErr)
		}
	}()

	for rows.Next() {
		var (
			transaction domain.Transaction
			description sql.NullString
			metadata    []byte
		)
		if err := rows.Scan(
			&transaction.ID,
			&transaction.AccountID,
			&transaction.Amount,
			&transaction.Operation,
			&transaction.Status,
			&description,
			&metadata,
			&transaction.CreatedAt,
		); err != nil {
			return accountStatement{}, fmt.Errorf("scan account transaction: %w", err)
		}
		transaction.Description = description.String

		if len(metadata) > 0 && string(metadata) != "null" {
			if err := json.Unmarshal(metadata, &transaction.Metadata); err != nil {
				return accountStatement{}, fmt.Errorf("decode transaction metadata: %w", err)
			}
		}
		statement.RecentTransactions = append(statement.RecentTransactions, transaction)
	}

	if err := rows.Err(); err != nil {
		return accountStatement{}, fmt.Errorf("iterate account transactions: %w", err)
	}

	return statement, nil
}

func newUUID() (string, error) {
	var value [16]byte
	if _, err := rand.Read(value[:]); err != nil {
		return "", fmt.Errorf("read cryptographic randomness: %w", err)
	}
	value[6] = (value[6] & 0x0f) | 0x40
	value[8] = (value[8] & 0x3f) | 0x80
	return fmt.Sprintf(
		"%08x-%04x-%04x-%04x-%012x",
		value[0:4],
		value[4:6],
		value[6:8],
		value[8:10],
		value[10:16],
	), nil
}

func writeJSON(response http.ResponseWriter, status int, payload any) {
	response.Header().Set("Content-Type", "application/json")
	response.WriteHeader(status)
	if err := json.NewEncoder(response).Encode(payload); err != nil {
		slog.Error("failed to encode HTTP response", slog.Any("error", err))
	}
}

func writeError(response http.ResponseWriter, status int, message string) {
	writeJSON(response, status, map[string]string{"error": message})
}

func requiredEnvironment(name string) (string, error) {
	value := strings.TrimSpace(os.Getenv(name))
	if value == "" {
		return "", fmt.Errorf("environment variable %s is required", name)
	}
	return value, nil
}

func environmentOrDefault(name, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(name)); value != "" {
		return value
	}
	return fallback
}
