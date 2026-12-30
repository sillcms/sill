package main

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/comments"
)

// commentSigner returns what signs visitor comment forms. main takes it from
// here so that a test can check which key that is.
func commentSigner(ctx context.Context, pool *pgxpool.Pool, sessionSecret string) (*comments.TokenSigner, error) {
	return comments.LoadTokenSigner(ctx, pool, sessionSecret)
}
