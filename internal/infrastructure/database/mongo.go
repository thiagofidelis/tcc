package database

import (
	"context"
	"errors"
	"fmt"

	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
	"go.mongodb.org/mongo-driver/mongo/readpref"
)

// NewMongoConnection creates and validates the shared MongoDB database instance.
// The caller should retain the instance for dependency injection and disconnect
// its client during shutdown.
func NewMongoConnection(ctx context.Context, connectionString, databaseName string) (*mongo.Database, error) {
	client, err := mongo.Connect(ctx, options.Client().ApplyURI(connectionString))
	if err != nil {
		return nil, fmt.Errorf("connect to MongoDB: %w", err)
	}

	if err := client.Ping(ctx, readpref.Primary()); err != nil {
		if disconnectErr := client.Disconnect(ctx); disconnectErr != nil {
			return nil, fmt.Errorf("initialize MongoDB: %w", errors.Join(
				fmt.Errorf("ping MongoDB: %w", err),
				fmt.Errorf("disconnect client: %w", disconnectErr),
			))
		}
		return nil, fmt.Errorf("ping MongoDB: %w", err)
	}

	return client.Database(databaseName), nil
}
