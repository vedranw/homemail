// Package store keeps messages in Postgres.
package store

import (
	"context"
	"database/sql"
	"fmt"

	// Registers the "pgx" driver for database/sql, which goose uses.
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"github.com/vedranw/homemail/migrations"
)

// Migrate applies all pending migrations and returns how many it applied.
// Running it again when the database is up to date applies nothing.
func Migrate(ctx context.Context, databaseURL string) (int, error) {
	db, err := sql.Open("pgx", databaseURL)
	if err != nil {
		return 0, fmt.Errorf("open database: %w", err)
	}
	defer db.Close()

	// sql.Open does not connect; ping so a wrong URL or a stopped database
	// gives a clear error here and not in the middle of a migration.
	if err := db.PingContext(ctx); err != nil {
		return 0, fmt.Errorf("connect to database: %w", err)
	}

	provider, err := goose.NewProvider(goose.DialectPostgres, db, migrations.FS)
	if err != nil {
		return 0, fmt.Errorf("create migration provider: %w", err)
	}

	results, err := provider.Up(ctx)
	if err != nil {
		return len(results), fmt.Errorf("apply migrations: %w", err)
	}
	return len(results), nil
}
