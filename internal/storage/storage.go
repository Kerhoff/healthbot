// Package storage holds the pgx repositories. Every selection and index in
// here is scoped to non-deleted rows: removal is always a soft delete.
package storage

import (
	"context"
	"embed"
	"errors"
	"fmt"

	"github.com/golang-migrate/migrate/v4"
	_ "github.com/golang-migrate/migrate/v4/database/postgres" // postgres driver for migrate
	"github.com/golang-migrate/migrate/v4/source/iofs"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

// Querier is the subset of pgx used by the repositories. Both *pgxpool.Pool and
// pgx.Tx satisfy it, so a repository call can join a caller's transaction.
type Querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// Connect opens a pool and verifies it can reach the database.
func Connect(ctx context.Context, dsn string) (*pgxpool.Pool, error) {
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return nil, fmt.Errorf("pgxpool.New: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("db ping: %w", err)
	}
	return pool, nil
}

// Migrate applies all pending migrations. Migrations are embedded so the binary
// carries its own schema and no separate artifact has to be shipped.
func Migrate(dsn string) error {
	src, err := iofs.New(migrationsFS, "migrations")
	if err != nil {
		return fmt.Errorf("iofs.New: %w", err)
	}
	m, err := migrate.NewWithSourceInstance("iofs", src, dsn)
	if err != nil {
		return fmt.Errorf("migrate.New: %w", err)
	}
	defer func() {
		srcErr, dbErr := m.Close()
		_, _ = srcErr, dbErr
	}()
	if err := m.Up(); err != nil && !errors.Is(err, migrate.ErrNoChange) {
		return fmt.Errorf("migrate.Up: %w", err)
	}
	return nil
}

// Sentinel errors. The invariants they represent are enforced by the database,
// not by application code; these values simply give the service layer something
// legible to branch on.
var (
	// ErrNotFound is returned when a row does not exist or is soft-deleted.
	ErrNotFound = errors.New("not found")
	// ErrActiveFastExists means the user already has an open fasting session.
	// Raised by the partial unique index uq_fasting_logs_one_active.
	ErrActiveFastExists = errors.New("an active fasting session already exists")
	// ErrOverlappingFast means the session would overlap an existing one.
	// Raised by the exclusion constraint fasting_logs_no_overlap.
	ErrOverlappingFast = errors.New("fasting session overlaps an existing one")
	// ErrDuplicateDoseSlot means this dose was already scheduled.
	ErrDuplicateDoseSlot = errors.New("dose already scheduled for this slot")
	// ErrOutOfRange means a value failed a CHECK constraint.
	ErrOutOfRange = errors.New("value out of the allowed range")
)

// mapErr translates database-level invariant violations into sentinel errors.
// The mapping is keyed on constraint names, so renaming a constraint in a
// migration must be mirrored here.
func mapErr(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		return err
	}
	switch pgErr.ConstraintName {
	case "uq_fasting_logs_one_active":
		return fmt.Errorf("%w: %v", ErrActiveFastExists, pgErr.Message)
	case "fasting_logs_no_overlap":
		return fmt.Errorf("%w: %v", ErrOverlappingFast, pgErr.Message)
	case "uq_medication_logs_slot":
		return fmt.Errorf("%w: %v", ErrDuplicateDoseSlot, pgErr.Message)
	}
	if pgErr.Code == "23514" { // check_violation
		return fmt.Errorf("%w: %s", ErrOutOfRange, pgErr.ConstraintName)
	}
	return err
}
