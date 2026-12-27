package auth

import (
	"context"
	"errors"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
)

// OIDCConnectedMailArgs tells one user that a provider account was connected.
type OIDCConnectedMailArgs struct {
	UserID   uuid.UUID `json:"user_id"`
	Provider string    `json:"provider"`
	Email    string    `json:"email"`
}

func (OIDCConnectedMailArgs) Kind() string { return "oidc_connected_mail" }

func (OIDCConnectedMailArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{MaxAttempts: 10}
}

// OIDCDisconnectedMailArgs tells one user that a provider account was
// disconnected.
type OIDCDisconnectedMailArgs struct {
	UserID   uuid.UUID `json:"user_id"`
	Provider string    `json:"provider"`
	Email    string    `json:"email"`
}

func (OIDCDisconnectedMailArgs) Kind() string { return "oidc_disconnected_mail" }

func (OIDCDisconnectedMailArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{MaxAttempts: 10}
}

type oidcIdentityMailSender struct {
	pool     *pgxpool.Pool
	mailer   Mailer
	adminURL string
}

func newOIDCIdentityMailSender(pool *pgxpool.Pool, mailer Mailer, adminURL string) oidcIdentityMailSender {
	return oidcIdentityMailSender{pool: pool, mailer: mailer, adminURL: strings.TrimRight(adminURL, "/")}
}

func (s oidcIdentityMailSender) send(ctx context.Context, userID uuid.UUID, connected bool, provider, accountEmail string) error {
	var email string
	err := s.pool.QueryRow(ctx, `SELECT email FROM users WHERE id = $1 AND deactivated_at IS NULL`, userID).Scan(&email)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if connected {
		return s.mailer.Send(ctx, oidcAccountConnectedMail(s.adminURL, email, provider, accountEmail))
	}
	return s.mailer.Send(ctx, oidcAccountDisconnectedMail(s.adminURL, email, provider, accountEmail))
}

type OIDCConnectedWorker struct {
	river.WorkerDefaults[OIDCConnectedMailArgs]
	sender oidcIdentityMailSender
}

// NewOIDCConnectedWorker sends the notices of a connected account through
// mailer.
func NewOIDCConnectedWorker(pool *pgxpool.Pool, mailer Mailer, adminURL string) *OIDCConnectedWorker {
	return &OIDCConnectedWorker{sender: newOIDCIdentityMailSender(pool, mailer, adminURL)}
}

func (w *OIDCConnectedWorker) Work(ctx context.Context, job *river.Job[OIDCConnectedMailArgs]) error {
	return w.sender.send(ctx, job.Args.UserID, true, job.Args.Provider, job.Args.Email)
}

type OIDCDisconnectedWorker struct {
	river.WorkerDefaults[OIDCDisconnectedMailArgs]
	sender oidcIdentityMailSender
}

// NewOIDCDisconnectedWorker sends the notices of a disconnected account
// through mailer.
func NewOIDCDisconnectedWorker(pool *pgxpool.Pool, mailer Mailer, adminURL string) *OIDCDisconnectedWorker {
	return &OIDCDisconnectedWorker{sender: newOIDCIdentityMailSender(pool, mailer, adminURL)}
}

func (w *OIDCDisconnectedWorker) Work(ctx context.Context, job *river.Job[OIDCDisconnectedMailArgs]) error {
	return w.sender.send(ctx, job.Args.UserID, false, job.Args.Provider, job.Args.Email)
}
