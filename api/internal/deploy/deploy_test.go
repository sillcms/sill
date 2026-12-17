package deploy_test

import (
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"

	"gocms/api/internal/deploy"
)

func staticJob(reason string) *river.Job[deploy.StaticDeployArgs] {
	return &river.Job[deploy.StaticDeployArgs]{Args: deploy.StaticDeployArgs{Reason: reason}}
}

func onlyDeploy(t *testing.T, pool *pgxpool.Pool) (status, detail string) {
	t.Helper()
	if err := pool.QueryRow(t.Context(), `SELECT status, detail FROM deploys ORDER BY id DESC LIMIT 1`).Scan(&status, &detail); err != nil {
		t.Fatalf("read deploy: %v", err)
	}
	return status, detail
}

func deployCount(t *testing.T, pool *pgxpool.Pool) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM deploys`).Scan(&n); err != nil {
		t.Fatalf("count deploys: %v", err)
	}
	return n
}
