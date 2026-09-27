package main

import (
	"context"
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

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/readpref"
)

const (
	queryDefaultAddress  = ":8080"
	defaultMongoDatabase = "tcc"
	queryShutdownTimeout = 10 * time.Second
)

type accountStatement struct {
	AccountID          string               `json:"account_id" bson:"account_id"`
	CurrentBalance     int64                `json:"current_balance" bson:"current_balance"`
	RecentTransactions []domain.Transaction `json:"recent_transactions" bson:"recent_transactions"`
}

type statementHandler struct {
	collection *mongo.Collection
}

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, nil)))

	if err := run(); err != nil {
		slog.Error("api-query stopped", slog.Any("error", err))
		os.Exit(1)
	}
}

func run() error {
	mongoURI, err := requiredEnvironment("MONGO_URI")
	if err != nil {
		return err
	}
	mongoDatabase := environmentOrDefault("MONGO_DATABASE", defaultMongoDatabase)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	db, err := database.NewMongoConnection(ctx, mongoURI, mongoDatabase)
	if err != nil {
		return fmt.Errorf("initialize api-query MongoDB: %w", err)
	}
	defer func() {
		disconnectCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if disconnectErr := db.Client().Disconnect(disconnectCtx); disconnectErr != nil {
			slog.Error("failed to disconnect MongoDB", slog.Any("error", disconnectErr))
		}
	}()

	handler := statementHandler{collection: db.Collection("account_statements")}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /accounts/{id}/statement", handler.getAccountStatement)
	mux.HandleFunc("GET /health", mongoHealthHandler(db.Client()))
	mux.Handle("/debug/pprof/", http.DefaultServeMux)

	server := &http.Server{
		Addr:              environmentOrDefault("HTTP_ADDR", queryDefaultAddress),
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
		slog.Info("shutting down api-query")
	case err := <-serverErrors:
		if !errors.Is(err, http.ErrServerClosed) {
			serveErr = fmt.Errorf("serve api-query HTTP: %w", err)
		}
		stop()
	}

	shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), queryShutdownTimeout)
	shutdownErr := server.Shutdown(shutdownCtx)
	cancelShutdown()
	if shutdownErr != nil {
		shutdownErr = fmt.Errorf("shutdown api-query HTTP: %w", shutdownErr)
	}

	serverWG.Wait()
	return errors.Join(serveErr, shutdownErr)
}

func mongoHealthHandler(client *mongo.Client) http.HandlerFunc {
	return func(response http.ResponseWriter, request *http.Request) {
		ctx, cancel := context.WithTimeout(request.Context(), time.Second)
		defer cancel()

		if err := client.Ping(ctx, readpref.Primary()); err != nil {
			slog.ErrorContext(ctx, "MongoDB readiness check failed", slog.Any("error", err))
			writeError(response, http.StatusServiceUnavailable, "service unavailable")
			return
		}

		writeJSON(response, http.StatusOK, map[string]string{"status": "ok"})
	}
}

func (h statementHandler) getAccountStatement(response http.ResponseWriter, request *http.Request) {
	accountID := strings.TrimSpace(request.PathValue("id"))
	if accountID == "" {
		writeError(response, http.StatusBadRequest, "account ID is required")
		return
	}

	var statement accountStatement
	err := h.collection.FindOne(
		request.Context(),
		bson.M{"account_id": accountID},
	).Decode(&statement)
	if errors.Is(err, mongo.ErrNoDocuments) {
		writeError(response, http.StatusNotFound, "account statement not found")
		return
	}
	if err != nil {
		slog.ErrorContext(
			request.Context(),
			"failed to read account statement",
			slog.String("account_id", accountID),
			slog.Any("error", err),
		)
		writeError(response, http.StatusInternalServerError, "failed to read account statement")
		return
	}

	if statement.RecentTransactions == nil {
		statement.RecentTransactions = make([]domain.Transaction, 0)
	}
	writeJSON(response, http.StatusOK, statement)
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
