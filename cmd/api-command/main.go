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
	inframessaging "tcc/internal/infrastructure/messaging"
	polyglotmessaging "tcc/internal/polyglot/messaging"
	"tcc/internal/polyglot/repository"
	"tcc/internal/polyglot/worker"

	amqp "github.com/rabbitmq/amqp091-go"
)

const (
	commandDefaultAddress = ":8080"
	rabbitMQExchange      = "transactions"
	rabbitMQRoutingKey    = "transaction.created"
	rabbitMQDefaultQueue  = "transactions"
	shutdownTimeout       = 10 * time.Second
)

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, nil)))

	if err := run(); err != nil {
		slog.Error("api-command stopped", slog.Any("error", err))
		os.Exit(1)
	}
}

func run() error {
	postgresDSN, err := requiredEnvironment("POSTGRES_DSN")
	if err != nil {
		return err
	}
	rabbitMQURL, err := requiredEnvironment("RABBITMQ_URL")
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	db, err := database.NewPostgresConnection(ctx, postgresDSN)
	if err != nil {
		return fmt.Errorf("initialize api-command PostgreSQL: %w", err)
	}
	defer func() {
		if closeErr := db.Close(); closeErr != nil {
			slog.Error("failed to close PostgreSQL", slog.Any("error", closeErr))
		}
	}()

	rabbitConn, rabbitChannel, err := inframessaging.NewRabbitMQConnection(ctx, rabbitMQURL)
	if err != nil {
		return fmt.Errorf("initialize api-command RabbitMQ: %w", err)
	}
	defer func() {
		if closeErr := rabbitConn.Close(); closeErr != nil && !errors.Is(closeErr, amqp.ErrClosed) {
			slog.Error("failed to close RabbitMQ connection", slog.Any("error", closeErr))
		}
	}()
	defer func() {
		if closeErr := rabbitChannel.Close(); closeErr != nil && !errors.Is(closeErr, amqp.ErrClosed) {
			slog.Error("failed to close RabbitMQ channel", slog.Any("error", closeErr))
		}
	}()

	queueName := environmentOrDefault("RABBITMQ_QUEUE", rabbitMQDefaultQueue)
	if err := declareRabbitMQTopology(rabbitChannel, queueName); err != nil {
		return err
	}

	transactionRepository := repository.NewPostgresTransactionRepository(db)
	publisher, err := polyglotmessaging.NewRabbitMQPublisher(rabbitChannel)
	if err != nil {
		return fmt.Errorf("initialize RabbitMQ publisher: %w", err)
	}
	relay := worker.NewOutboxRelay(db, publisher)

	var relayWG sync.WaitGroup
	relayWG.Add(1)
	go relay.Start(ctx, &relayWG, 500*time.Millisecond)

	mux := http.NewServeMux()
	mux.HandleFunc("POST /transactions", createTransactionHandler(transactionRepository))
	mux.HandleFunc("GET /health", commandHealthHandler(db, rabbitConn, rabbitChannel))
	mux.HandleFunc("GET /debug/dbstats", databaseStatsHandler(db))
	mux.Handle("/debug/pprof/", http.DefaultServeMux)

	server := &http.Server{
		Addr:              environmentOrDefault("HTTP_ADDR", commandDefaultAddress),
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
		slog.Info("shutting down api-command")
	case err := <-serverErrors:
		if !errors.Is(err, http.ErrServerClosed) {
			serveErr = fmt.Errorf("serve api-command HTTP: %w", err)
		}
		stop()
	}

	shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), shutdownTimeout)
	shutdownErr := server.Shutdown(shutdownCtx)
	cancelShutdown()
	if shutdownErr != nil {
		shutdownErr = fmt.Errorf("shutdown api-command HTTP: %w", shutdownErr)
	}

	stop()
	relayWG.Wait()
	serverWG.Wait()

	return errors.Join(serveErr, shutdownErr)
}

func commandHealthHandler(
	db *sql.DB,
	connection *amqp.Connection,
	channel *amqp.Channel,
) http.HandlerFunc {
	return func(response http.ResponseWriter, request *http.Request) {
		ctx, cancel := context.WithTimeout(request.Context(), time.Second)
		defer cancel()

		if err := db.PingContext(ctx); err != nil {
			slog.ErrorContext(ctx, "PostgreSQL readiness check failed", slog.Any("error", err))
			writeError(response, http.StatusServiceUnavailable, "service unavailable")
			return
		}
		if connection.IsClosed() || channel.IsClosed() {
			slog.ErrorContext(ctx, "RabbitMQ readiness check failed")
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

func createTransactionHandler(transactionRepository domain.TransactionRepository) http.HandlerFunc {
	return func(response http.ResponseWriter, request *http.Request) {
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

		if err := transactionRepository.Create(request.Context(), transaction); err != nil {
			slog.ErrorContext(
				request.Context(),
				"failed to create transaction",
				slog.String("transaction_id", transaction.ID),
				slog.String("account_id", transaction.AccountID),
				slog.Any("error", err),
			)
			writeError(response, http.StatusInternalServerError, "failed to create transaction")
			return
		}

		writeJSON(response, http.StatusCreated, transaction)
	}
}

func declareRabbitMQTopology(channel *amqp.Channel, queueName string) error {
	if err := channel.ExchangeDeclare(rabbitMQExchange, "direct", true, false, false, false, nil); err != nil {
		return fmt.Errorf("declare RabbitMQ exchange: %w", err)
	}
	if _, err := channel.QueueDeclare(queueName, true, false, false, false, nil); err != nil {
		return fmt.Errorf("declare RabbitMQ queue: %w", err)
	}
	if err := channel.QueueBind(queueName, rabbitMQRoutingKey, rabbitMQExchange, false, nil); err != nil {
		return fmt.Errorf("bind RabbitMQ queue: %w", err)
	}
	return nil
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
