//go:build integration

// Package storage's integration tests run against a real PostgreSQL instance.
// They are behind the `integration` build tag because they need Docker:
//
//	go test -tags=integration ./internal/storage/...
package storage_test

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/kerhoff/healthbot/internal/storage"
)

var (
	testDSN  string
	testPool *pgxpool.Pool
)

// TestMain owns the container lifecycle. The body lives in a helper returning
// an exit code so that os.Exit never skips the deferred cleanup.
func TestMain(m *testing.M) {
	os.Exit(runSuite(m))
}

func runSuite(m *testing.M) int {
	ctx := context.Background()

	container, err := postgres.Run(ctx, "postgres:16-alpine",
		postgres.WithDatabase("healthbot"),
		postgres.WithUsername("healthbot"),
		postgres.WithPassword("healthbot"),
		testcontainers.WithWaitStrategy(
			wait.ForLog("database system is ready to accept connections").
				WithOccurrence(2).
				WithStartupTimeout(2*time.Minute)),
	)
	if err != nil {
		fmt.Fprintf(os.Stderr, "could not start postgres: %v\n", err)
		return 1
	}
	defer func() {
		if err := testcontainers.TerminateContainer(container); err != nil {
			fmt.Fprintf(os.Stderr, "could not terminate postgres: %v\n", err)
		}
	}()

	testDSN, err = container.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		fmt.Fprintf(os.Stderr, "connection string: %v\n", err)
		return 1
	}

	// Running the real migrations is part of the point: the constraints under
	// test are defined there, not in test fixtures.
	if err := storage.Migrate(testDSN); err != nil {
		fmt.Fprintf(os.Stderr, "migrations: %v\n", err)
		return 1
	}

	testPool, err = storage.Connect(ctx, testDSN)
	if err != nil {
		fmt.Fprintf(os.Stderr, "connect: %v\n", err)
		return 1
	}
	defer testPool.Close()

	return m.Run()
}

// truncate resets the data between tests while leaving the schema alone.
func truncate(t *testing.T) {
	t.Helper()
	_, err := testPool.Exec(context.Background(), `
		TRUNCATE meal_logs, medication_logs, medications, weight_logs,
		         body_measurements, fasting_logs, users RESTART IDENTITY CASCADE`)
	if err != nil {
		t.Fatalf("truncate: %v", err)
	}
}
