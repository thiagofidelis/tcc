package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	_ "net/http/pprof"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"tcc/internal/infrastructure/database"
	inframessaging "tcc/internal/infrastructure/messaging"
	"tcc/internal/polyglot/repository"
	"tcc/internal/polyglot/worker"

	amqp "github.com/rabbitmq/amqp091-go"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/readpref"
)

const (
	workerDefaultHealthAddress = ":8080"
	workerDefaultMongoDatabase = "tcc"
	workerDefaultQueue         = "transactions"
	workerRabbitMQExchange     = "transactions"
	workerRabbitMQRoutingKey   = "transaction.created"
	workerDefaultConcurrency   = 50
	workerShutdownTimeout      = 10 * time.Second
)

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, nil)))

	if err := run(); err != nil {
		slog.Error("sync worker stopped", slog.Any("error", err))
		os.Exit(1)
	}
}

func run() error {
	rabbitMQURL, err := requiredEnvironment("RABBITMQ_URL")
	if err != nil {
		return err
	}
	mongoURI, err := requiredEnvironment("MONGO_URI")
	if err != nil {
		return err
	}
	concurrency, err := environmentPositiveInt("WORKER_CONCURRENCY", workerDefaultConcurrency)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	rabbitConn, rabbitChannel, err := inframessaging.NewRabbitMQConnection(ctx, rabbitMQURL)
	if err != nil {
		return fmt.Errorf("initialize worker RabbitMQ: %w", err)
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

	queueName := environmentOrDefault("RABBITMQ_QUEUE", workerDefaultQueue)
	if err := declareRabbitMQTopology(rabbitChannel, queueName); err != nil {
		return err
	}

	mongoDatabase := environmentOrDefault("MONGO_DATABASE", workerDefaultMongoDatabase)
	mongoDB, err := database.NewMongoConnection(ctx, mongoURI, mongoDatabase)
	if err != nil {
		return fmt.Errorf("initialize worker MongoDB: %w", err)
	}
	defer func() {
		disconnectCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if disconnectErr := mongoDB.Client().Disconnect(disconnectCtx); disconnectErr != nil {
			slog.Error("failed to disconnect MongoDB", slog.Any("error", disconnectErr))
		}
	}()

	readRepository := repository.NewMongoReadRepository(mongoDB)
	consumer := worker.NewSyncConsumer(rabbitChannel, readRepository)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", healthHandler(mongoDB.Client(), rabbitConn, rabbitChannel))
	mux.Handle("/debug/pprof/", http.DefaultServeMux)
	healthServer := &http.Server{
		Addr:              environmentOrDefault("HEALTH_ADDR", workerDefaultHealthAddress),
		Handler:           mux,
		ReadHeaderTimeout: 3 * time.Second,
		ReadTimeout:       5 * time.Second,
		WriteTimeout:      5 * time.Second,
		IdleTimeout:       30 * time.Second,
	}

	var healthWG sync.WaitGroup
	healthErrors := make(chan error, 1)
	healthWG.Add(1)
	go func() {
		defer healthWG.Done()
		serveErr := healthServer.ListenAndServe()
		healthErrors <- serveErr
		if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			slog.Error("health server failed", slog.Any("error", serveErr))
			stop()
		}
	}()

	var consumerWG sync.WaitGroup
	consumerWG.Add(1)
	consumerErr := consumer.Start(ctx, &consumerWG, queueName, concurrency)
	if consumerErr != nil && !errors.Is(consumerErr, context.Canceled) {
		consumerErr = fmt.Errorf("run sync consumer: %w", consumerErr)
	} else {
		consumerErr = nil
	}
	stop()

	shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), workerShutdownTimeout)
	shutdownErr := healthServer.Shutdown(shutdownCtx)
	cancelShutdown()
	if shutdownErr != nil {
		shutdownErr = fmt.Errorf("shutdown worker health server: %w", shutdownErr)
	}

	consumerWG.Wait()
	healthWG.Wait()
	healthErr := <-healthErrors
	if errors.Is(healthErr, http.ErrServerClosed) {
		healthErr = nil
	} else if healthErr != nil {
		healthErr = fmt.Errorf("serve worker health HTTP: %w", healthErr)
	}

	return errors.Join(consumerErr, healthErr, shutdownErr)
}

func healthHandler(
	client *mongo.Client,
	connection *amqp.Connection,
	channel *amqp.Channel,
) http.HandlerFunc {
	return func(response http.ResponseWriter, request *http.Request) {
		ctx, cancel := context.WithTimeout(request.Context(), time.Second)
		defer cancel()

		if connection.IsClosed() || channel.IsClosed() {
			slog.ErrorContext(ctx, "RabbitMQ readiness check failed")
			writeHealthResponse(ctx, response, http.StatusServiceUnavailable, `{"status":"unavailable"}`)
			return
		}
		if err := client.Ping(ctx, readpref.Primary()); err != nil {
			slog.ErrorContext(ctx, "MongoDB readiness check failed", slog.Any("error", err))
			writeHealthResponse(ctx, response, http.StatusServiceUnavailable, `{"status":"unavailable"}`)
			return
		}

		writeHealthResponse(ctx, response, http.StatusOK, `{"status":"ok"}`)
	}
}

func writeHealthResponse(ctx context.Context, response http.ResponseWriter, status int, body string) {
	response.Header().Set("Content-Type", "application/json")
	response.WriteHeader(status)
	if _, err := response.Write([]byte(body)); err != nil {
		slog.ErrorContext(ctx, "failed to write health response", slog.Any("error", err))
	}
}

func declareRabbitMQTopology(channel *amqp.Channel, queueName string) error {
	if err := channel.ExchangeDeclare(workerRabbitMQExchange, "direct", true, false, false, false, nil); err != nil {
		return fmt.Errorf("declare RabbitMQ exchange: %w", err)
	}
	if _, err := channel.QueueDeclare(queueName, true, false, false, false, nil); err != nil {
		return fmt.Errorf("declare RabbitMQ queue: %w", err)
	}
	if err := channel.QueueBind(queueName, workerRabbitMQRoutingKey, workerRabbitMQExchange, false, nil); err != nil {
		return fmt.Errorf("bind RabbitMQ queue: %w", err)
	}
	return nil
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

func environmentPositiveInt(name string, fallback int) (int, error) {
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
