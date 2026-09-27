package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	_ "github.com/lib/pq"
)

const postgresConnMaxLifetime = 30 * time.Minute

// NewPostgresConnection creates and validates a PostgreSQL connection pool.
// The caller owns the returned pool and must close it during shutdown.
func NewPostgresConnection(ctx context.Context, connectionString string) (*sql.DB, error) {
	db, err := sql.Open("postgres", connectionString)
	if err != nil {
		return nil, fmt.Errorf("open PostgreSQL connection: %w", err)
	}

	db.SetMaxOpenConns(50)
	db.SetMaxIdleConns(10)
	db.SetConnMaxLifetime(postgresConnMaxLifetime)

	if err := db.PingContext(ctx); err != nil {
		if closeErr := db.Close(); closeErr != nil {
			return nil, fmt.Errorf("initialize PostgreSQL: %w", errors.Join(
				fmt.Errorf("ping PostgreSQL: %w", err),
				fmt.Errorf("close connection pool: %w", closeErr),
			))
		}
		return nil, fmt.Errorf("ping PostgreSQL: %w", err)
	}

	return db, nil
}
