package repository

import (
	"context"
	"errors"
	"fmt"

	"github.com/dhawalhost/gokit/x/migration"
	"github.com/dhawalhost/hookento/migrations"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
)

// Migrate brings the schema up to date. A Postgres lock lets several instances start at once.
func Migrate(ctx context.Context, pool *pgxpool.Pool) error {
	conn, err := pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock(727001)`); err != nil {
		return err
	}
	defer conn.Exec(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock(727001)`) //nolint:errcheck // released with the connection anyway

	list, err := migration.LoadFromFS(migrations.FS, ".")
	if err != nil {
		return err
	}
	db := stdlib.OpenDBFromPool(pool)
	defer db.Close() //nolint:errcheck // doesn't close the pool
	m, err := migration.NewSQL(db, list)
	if err != nil {
		return err
	}
	if err := m.Up(ctx); err != nil && !errors.Is(err, migration.ErrNoChange) {
		return fmt.Errorf("migrate: %w", err)
	}
	return nil
}
