package notifications

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"gocms/api/internal/auth"
)

// TokenExpiryArgs runs the daily sweep for API tokens entering their
// reminder window.
type TokenExpiryArgs struct{}

func (TokenExpiryArgs) Kind() string { return "notify_expiring_tokens" }

func (TokenExpiryArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{
		Queue: "deploy", MaxAttempts: 5,
		UniqueOpts: river.UniqueOpts{ByState: []rivertype.JobState{
			rivertype.JobStateAvailable, rivertype.JobStatePending, rivertype.JobStateRetryable,
			rivertype.JobStateRunning, rivertype.JobStateScheduled,
		}},
	}
}

type TokenExpiryWorker struct {
	river.WorkerDefaults[TokenExpiryArgs]
	store *Store
}

func NewTokenExpiryWorker(store *Store) *TokenExpiryWorker {
	return &TokenExpiryWorker{store: store}
}

// Work notifies each active owner once per token that expires within
// auth.TokenExpiryReminder; the token id is the dedupe key.
func (w *TokenExpiryWorker) Work(ctx context.Context, _ *river.Job[TokenExpiryArgs]) error {
	return pgx.BeginFunc(ctx, w.store.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT t.id, t.user_id, t.name, t.expires_at
			FROM api_tokens t
			JOIN users u ON u.id = t.user_id AND u.deactivated_at IS NULL
			WHERE t.expires_at > now() AND t.expires_at <= now() + make_interval(secs => $1)
			ORDER BY t.expires_at`, auth.TokenExpiryReminder.Seconds())
		if err != nil {
			return fmt.Errorf("find expiring tokens: %w", err)
		}
		type expiring struct {
			ID, UserID uuid.UUID
			Name       string
			ExpiresAt  time.Time
		}
		tokens, err := pgx.CollectRows(rows, pgx.RowToStructByPos[expiring])
		if err != nil {
			return fmt.Errorf("find expiring tokens: %w", err)
		}
		for _, t := range tokens {
			if _, err := w.store.Notify(ctx, tx, t.UserID, tokenExpiring(t.ID, t.Name, t.ExpiresAt)); err != nil {
				return err
			}
		}
		return nil
	})
}

func tokenExpiring(id uuid.UUID, name string, expiresAt time.Time) New {
	if name == "" {
		name = "unnamed"
	}
	return New{
		Event:     EventTokenExpiring,
		Title:     fmt.Sprintf("Your API token %q expires soon", name),
		Body:      fmt.Sprintf("Your API token %q expires on %s UTC. Create a new token before then if you still need one.", name, expiresAt.UTC().Format("2 January 2006 15:04")),
		Link:      "/tokens",
		DedupeKey: "token-expiry:" + id.String(),
	}
}

func TokenExpiryPeriodicJob() *river.PeriodicJob {
	return river.NewPeriodicJob(river.PeriodicInterval(24*time.Hour), func() (river.JobArgs, *river.InsertOpts) {
		return TokenExpiryArgs{}, nil
	}, &river.PeriodicJobOpts{RunOnStart: true})
}
