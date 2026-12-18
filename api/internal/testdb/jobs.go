package testdb

import (
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
)

// Jobs is a River client that only queues: a test that needs a job to run
// reads it back with QueuedArgs and calls the worker itself.
func Jobs(t *testing.T, pool *pgxpool.Pool) *river.Client[pgx.Tx] {
	t.Helper()
	jobs, err := river.NewClient[pgx.Tx](riverpgxv5.New(pool), &river.Config{})
	if err != nil {
		t.Fatalf("river client: %v", err)
	}
	return jobs
}

// QueuedArgs returns the arguments of every available job of kind, oldest first.
func QueuedArgs[T any](t *testing.T, pool *pgxpool.Pool, kind string) []T {
	t.Helper()
	rows, err := pool.Query(t.Context(), `SELECT args FROM river_job WHERE kind = $1 AND state = 'available' ORDER BY id`, kind)
	if err != nil {
		t.Fatalf("read queued %s jobs: %v", kind, err)
	}
	queued, err := pgx.CollectRows(rows, pgx.RowTo[T])
	if err != nil {
		t.Fatalf("read queued %s jobs: %v", kind, err)
	}
	return queued
}
