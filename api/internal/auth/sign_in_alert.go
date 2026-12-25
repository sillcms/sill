package auth

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"

	"gocms/api/internal/db"
)

const (
	// signInAlertFailures failed sign-ins on one account within
	// signInAlertWindow are a suspicious run. So are fewer when they reach a
	// stricter lockout, which records none of the attempts it then refuses.
	signInAlertFailures = 5
	signInAlertWindow   = 15 * time.Minute
	// signInAlertMerge is how long an alert nobody answered takes in further
	// attempts, however far apart. Without it anyone who knows an email address
	// could have its owner notified and mailed every quarter of an hour.
	signInAlertMerge = 24 * time.Hour
)

// SignInAlert is a run of failed sign-ins on an account that its owner has not
// said was theirs. SucceededAt is set when a sign-in worked after the run.
type SignInAlert struct {
	ID             uuid.UUID  `json:"id"`
	FailedAttempts int64      `json:"failed_attempts"`
	FirstFailedAt  time.Time  `json:"first_failed_at"`
	LastFailedAt   time.Time  `json:"last_failed_at"`
	SucceededAt    *time.Time `json:"succeeded_at"`
}

// signInStep matches a sign-in step in login_history h. A password typed to
// confirm a change is given from inside a session, so it is no attempt to get in.
const signInStep = `h.method NOT IN ('reauth_password', 'reauth_totp')`

const signInFailure = `NOT h.success AND ` + signInStep

const signInAlertCols = `a.id, (SELECT count(*) FROM login_history h WHERE h.user_id = a.user_id AND ` + signInFailure + `
		AND h.created_at BETWEEN a.first_failed_at AND a.last_failed_at),
	a.first_failed_at, a.last_failed_at, a.succeeded_at`

func scanSignInAlert(row pgx.Row) (SignInAlert, error) {
	var a SignInAlert
	err := row.Scan(&a.ID, &a.FailedAttempts, &a.FirstFailedAt, &a.LastFailedAt, &a.SucceededAt)
	return a, err
}

// SetSignInAlertJobs sets the queue that recorded sign-ins are checked
// through. Without it no alert is raised; the server always sets it.
func (s *Store) SetSignInAlertJobs(jobs JobInserter) {
	s.signInJobs = jobs
}

// ListSignInAlerts returns the user's alerts that were not dismissed, newest
// first.
func (s *Store) ListSignInAlerts(ctx context.Context, userID uuid.UUID, limit, offset int) ([]SignInAlert, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+signInAlertCols+` FROM sign_in_alerts a
		WHERE a.user_id = $1 AND a.dismissed_at IS NULL
		ORDER BY a.last_failed_at DESC, a.id DESC LIMIT $2 OFFSET $3`, userID, limit, offset)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (SignInAlert, error) { return scanSignInAlert(row) })
}

// DismissSignInAlert records that the attempts were the user's own. Attempts
// made before it never raise another alert.
func (s *Store) DismissSignInAlert(ctx context.Context, userID, alertID uuid.UUID) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := lockSignInAlerts(ctx, tx, userID); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `UPDATE sign_in_alerts SET dismissed_at = COALESCE(dismissed_at, clock_timestamp())
			WHERE id = $1 AND user_id = $2`, alertID, userID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return nil
	})
}

// lockSignInAlerts makes the checks and dismissals of one account run one after
// the other, so two failures recorded at once raise one alert.
func lockSignInAlerts(ctx context.Context, tx pgx.Tx, userID uuid.UUID) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('sign_in_alerts:' || $1::text, 0))`, userID)
	return err
}

// SignInAlertArgs checks whether one login history row completes a suspicious
// run.
type SignInAlertArgs struct {
	LoginID uuid.UUID `json:"login_id"`
}

func (SignInAlertArgs) Kind() string { return "sign_in_alert" }

func (SignInAlertArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{MaxAttempts: 5}
}

// SignInAlertNotifier tells the account's owner about an alert inside tx. It
// runs when the alert is raised and again when a sign-in then succeeds.
type SignInAlertNotifier func(ctx context.Context, tx pgx.Tx, userID uuid.UUID, alert SignInAlert) error

type SignInAlertWorker struct {
	river.WorkerDefaults[SignInAlertArgs]
	pool   *pgxpool.Pool
	notify SignInAlertNotifier
}

func NewSignInAlertWorker(pool *pgxpool.Pool, notify SignInAlertNotifier) *SignInAlertWorker {
	return &SignInAlertWorker{pool: pool, notify: notify}
}

// Work reads the state as of the recorded sign-in rather than of now, so a job
// that runs late, twice or out of order raises nothing new. Jobs out of order
// are made up for: the check of a failure looks for a sign-in after it, and a
// dismissal made after a sign-in does not hide that sign-in.
func (w *SignInAlertWorker) Work(ctx context.Context, job *river.Job[SignInAlertArgs]) error {
	return pgx.BeginFunc(ctx, w.pool, func(tx pgx.Tx) error {
		var userID *uuid.UUID
		var success, step bool
		var at time.Time
		err := tx.QueryRow(ctx, `SELECT h.user_id, h.success, `+signInStep+`, h.created_at
			FROM login_history h WHERE h.id = $1`, job.Args.LoginID).Scan(&userID, &success, &step, &at)
		if errors.Is(err, pgx.ErrNoRows) || err == nil && (userID == nil || !step) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("load sign-in: %w", err)
		}
		if err := lockSignInAlerts(ctx, tx, *userID); err != nil {
			return err
		}
		return w.check(ctx, tx, *userID, success, at)
	})
}

func (w *SignInAlertWorker) check(ctx context.Context, tx pgx.Tx, userID uuid.UUID, success bool, at time.Time) error {
	// A dismissal or a sign-in that already closed an alert ends the run before
	// it. A dismissal made after the sign-in being checked does not count.
	var failures, needed int
	var first, last *time.Time
	if err := tx.QueryRow(ctx, `SELECT count(*), min(h.created_at), max(h.created_at),
			LEAST($4, (SELECT NULLIF(p.lockout_attempts, 0) FROM password_policy p WHERE p.id))
		FROM login_history h
		WHERE h.user_id = $1 AND `+signInFailure+`
			AND h.created_at <= $2 AND h.created_at > $2 - make_interval(secs => $3)
			AND h.created_at > COALESCE((SELECT max(GREATEST(
					CASE WHEN NOT ($5 AND a.dismissed_at > $2) THEN a.dismissed_at END, a.succeeded_at))
				FROM sign_in_alerts a WHERE a.user_id = $1), '-infinity')`,
		userID, at, signInAlertWindow.Seconds(), signInAlertFailures, success).Scan(&failures, &first, &last, &needed); err != nil {
		return fmt.Errorf("count failed sign-ins: %w", err)
	}
	run := failures >= needed
	var succeededAt *time.Time
	if success {
		succeededAt = &at
	}
	// An open alert takes in every attempt after its run, and a whole run from
	// before it, whose jobs came late. Anything else before it is not part of it.
	// A sign-in can fit two alerts when one was dismissed after it: it belongs to
	// the newest one whose own failures came before it.
	alert, err := scanSignInAlert(tx.QueryRow(ctx, `UPDATE sign_in_alerts a
		SET first_failed_at = CASE WHEN $3 THEN LEAST(a.first_failed_at, $4) ELSE a.first_failed_at END,
			last_failed_at = GREATEST(a.last_failed_at, (SELECT max(h.created_at) FROM login_history h
				WHERE h.user_id = $1 AND `+signInFailure+` AND h.created_at <= $2)),
			succeeded_at = $5
		WHERE a.id = (SELECT o.id FROM sign_in_alerts o
			CROSS JOIN LATERAL (SELECT count(*) >= $7 AS before FROM login_history h
				WHERE h.user_id = $1 AND `+signInFailure+` AND h.created_at BETWEEN o.first_failed_at AND $2) own
			WHERE o.user_id = $1 AND o.succeeded_at IS NULL
				AND (o.dismissed_at IS NULL OR $8 AND o.dismissed_at > $2)
				AND o.created_at > $2::timestamptz - make_interval(secs => $6)
				AND ($3 OR own.before)
			ORDER BY own.before DESC, o.created_at DESC LIMIT 1)
		RETURNING `+signInAlertCols, userID, at, run, first, succeededAt, signInAlertMerge.Seconds(), needed, success))
	switch {
	case err == nil && !success:
		return w.checkLaterSignIn(ctx, tx, userID, at)
	case errors.Is(err, pgx.ErrNoRows) && !run:
		return nil
	case errors.Is(err, pgx.ErrNoRows):
		id, err := db.NewID()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO sign_in_alerts (id, user_id, first_failed_at, last_failed_at, succeeded_at)
			VALUES ($1, $2, $3, $4, $5)`, id, userID, *first, *last, succeededAt); err != nil {
			return fmt.Errorf("insert sign-in alert: %w", err)
		}
		alert = SignInAlert{ID: id, FailedAttempts: int64(failures), FirstFailedAt: *first, LastFailedAt: *last, SucceededAt: succeededAt}
	case err != nil:
		return fmt.Errorf("update sign-in alert: %w", err)
	}
	if err := w.notify(ctx, tx, userID, alert); err != nil || success {
		return err
	}
	return w.checkLaterSignIn(ctx, tx, userID, at)
}

// checkLaterSignIn checks the first sign-in after the failure at failedAt
// again, once that failure is in an alert: the sign-in's own check may have run
// before there was one to add it to.
func (w *SignInAlertWorker) checkLaterSignIn(ctx context.Context, tx pgx.Tx, userID uuid.UUID, failedAt time.Time) error {
	var at *time.Time
	if err := tx.QueryRow(ctx, `SELECT min(h.created_at) FROM login_history h
		WHERE h.user_id = $1 AND h.success AND `+signInStep+`
			AND h.created_at > $2 AND h.created_at < $2::timestamptz + make_interval(secs => $3)`,
		userID, failedAt, signInAlertMerge.Seconds()).Scan(&at); err != nil {
		return fmt.Errorf("find a later sign-in: %w", err)
	}
	if at == nil {
		return nil
	}
	return w.check(ctx, tx, userID, true, *at)
}
