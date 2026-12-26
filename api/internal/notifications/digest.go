package notifications

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/email"
)

const (
	// digestHour is when the drafts digest goes out, in the site's time zone.
	digestHour = 8
	// digestLimit is how many drafts one digest lists.
	digestLimit = 50
	// digestLag keeps drafts of the last minute for the next digest. A
	// transaction has its time a moment before periodEnd can see it.
	digestLag = time.Minute
	// digestNoteTimeout bounds the write of how a mail went, which happens also
	// when the job was cancelled meanwhile.
	digestNoteTimeout = 5 * time.Second
)

// DraftsDigestArgs queues the digests of a day once its hour has come.
type DraftsDigestArgs struct{}

func (DraftsDigestArgs) Kind() string { return "drafts_digest" }

func (DraftsDigestArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{
		MaxAttempts: 5,
		UniqueOpts: river.UniqueOpts{ByState: []rivertype.JobState{
			rivertype.JobStateAvailable, rivertype.JobStatePending, rivertype.JobStateRetryable,
			rivertype.JobStateRunning, rivertype.JobStateScheduled,
		}},
	}
}

// DraftsDigestPeriodicJob looks every few minutes, and when a server starts,
// whether the hour has come. River's own schedule counts from the start of a
// server and knows no time zone.
func DraftsDigestPeriodicJob() *river.PeriodicJob {
	return river.NewPeriodicJob(river.PeriodicInterval(5*time.Minute), func() (river.JobArgs, *river.InsertOpts) {
		return DraftsDigestArgs{}, nil
	}, &river.PeriodicJobOpts{RunOnStart: true})
}

type DraftsDigestWorker struct {
	river.WorkerDefaults[DraftsDigestArgs]
	store *Store
	now   func() time.Time
}

func NewDraftsDigestWorker(store *Store) *DraftsDigestWorker {
	return &DraftsDigestWorker{store: store, now: time.Now}
}

// digestDay is the last day whose digestHour has come in loc, as a date in UTC.
func digestDay(now time.Time, loc *time.Location) time.Time {
	local := now.In(loc)
	y, m, d := local.Date()
	if local.Before(time.Date(y, m, d, digestHour, 0, 0, 0, loc)) {
		d--
	}
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

// Work queues one mail for each person who wants the digest. A day is queued
// once, also when nobody wants it, so that turning the digest on after that
// sends nothing before the next one. After several days without a server it
// queues only the last. DigestMailWorker decides who still gets a mail.
func (w *DraftsDigestWorker) Work(ctx context.Context, _ *river.Job[DraftsDigestArgs]) error {
	var zone string
	var queued *time.Time
	if err := w.store.pool.QueryRow(ctx, `SELECT COALESCE((SELECT timezone FROM site_settings LIMIT 1), 'UTC'),
		(SELECT digest_day FROM email_settings)`).Scan(&zone, &queued); err != nil {
		return fmt.Errorf("load digest day: %w", err)
	}
	loc, err := time.LoadLocation(zone)
	if err != nil {
		loc = time.UTC
	}
	day := digestDay(w.now(), loc)
	if queued != nil && !day.After(*queued) {
		return nil
	}
	return pgx.BeginFunc(ctx, w.store.pool, func(tx pgx.Tx) error {
		// The condition is part of the write, so of two servers one queues the day.
		tag, err := tx.Exec(ctx, `
			INSERT INTO email_settings (id, digest_day, updated_at) VALUES (true, $1, 'epoch')
			ON CONFLICT (id) DO UPDATE SET digest_day = EXCLUDED.digest_day
			WHERE email_settings.digest_day IS NULL OR email_settings.digest_day < EXCLUDED.digest_day`, day)
		if err != nil {
			return fmt.Errorf("claim digest day: %w", err)
		}
		if tag.RowsAffected() == 0 || w.store.jobs == nil {
			return nil
		}
		rows, err := tx.Query(ctx, `
			INSERT INTO draft_digests (user_id, day)
			SELECT p.user_id, $1 FROM notification_preferences p JOIN users u ON u.id = p.user_id
			WHERE u.deactivated_at IS NULL AND p.email_enabled AND (p.email_events ->> $2)::boolean
				AND NOT EXISTS (SELECT 1 FROM email_settings WHERE $2 = ANY(events_off))
			ON CONFLICT (user_id) DO UPDATE SET day = EXCLUDED.day, status = 'queued'
			WHERE draft_digests.day < EXCLUDED.day
			RETURNING user_id`, day, EventDraftsDigest)
		if err != nil {
			return fmt.Errorf("queue digests: %w", err)
		}
		people, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		if err != nil {
			return fmt.Errorf("queue digests: %w", err)
		}
		for _, id := range people {
			if _, err := w.store.jobs.InsertTx(ctx, tx, DigestMailArgs{UserID: id, Day: day.Format(time.DateOnly)}, nil); err != nil {
				return fmt.Errorf("enqueue digest mail: %w", err)
			}
		}
		return nil
	})
}

// DigestMailArgs sends one person the digest of one day.
type DigestMailArgs struct {
	UserID uuid.UUID `json:"user_id"`
	Day    string    `json:"day"`
}

func (DigestMailArgs) Kind() string { return "drafts_digest_mail" }

// InsertOpts lets a password reset or an invitation go before the digests that
// are queued at the same moment.
func (DigestMailArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{MaxAttempts: 10, Priority: 3}
}

type DigestMailWorker struct {
	river.WorkerDefaults[DigestMailArgs]
	pool     *pgxpool.Pool
	drafts   *content.Store
	mailer   Mailer
	adminURL string
	// now is the database's clock, which also dates the saves of drafts, at the
	// moment it is read and not at the start of the transaction.
	now func(context.Context, pgx.Tx) (time.Time, error)
}

// NewDigestMailWorker writes the digests from drafts, with links to adminURL.
func NewDigestMailWorker(pool *pgxpool.Pool, drafts *content.Store, mailer Mailer, adminURL string) *DigestMailWorker {
	now := func(ctx context.Context, tx pgx.Tx) (now time.Time, err error) {
		err = tx.QueryRow(ctx, `SELECT statement_timestamp()`).Scan(&now)
		return now, err
	}
	return &DigestMailWorker{pool: pool, drafts: drafts, mailer: mailer, adminURL: adminURL, now: now}
}

// Work writes the digest and sends it, from what the person may see and wants
// when it is claimed. It sends nothing when no draft waits, when the person or the
// site has turned the digest off, when the account is deactivated and when the
// address is marked. During the person's quiet hours it snoozes the job until they
// end, and while the person's mail of an earlier day is being sent until that one
// is done.
//
// A digest leaves the state 'queued' before it is sent and comes back to it only
// when the mail server surely did not take the mail. So one whose job broke off,
// or that the server did not confirm, is not sent again: its drafts are in the
// next day's.
func (w *DigestMailWorker) Work(ctx context.Context, job *river.Job[DigestMailArgs]) error {
	day, err := time.Parse(time.DateOnly, job.Args.Day)
	if err != nil {
		return river.JobCancel(fmt.Errorf("digest day: %w", err))
	}
	userID := job.Args.UserID
	var m *email.Message
	var until time.Time
	err = pgx.BeginFunc(ctx, w.pool, func(tx pgx.Tx) (err error) {
		m, until, err = w.claimTx(ctx, tx, job, day)
		return err
	})
	if err != nil || m == nil {
		return err
	}
	err = w.mailer.Send(ctx, *m)
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), digestNoteTimeout)
	defer cancel()
	switch {
	case err == nil:
		// The row can be the next day's by now. That day must not list these drafts again.
		if _, err := w.pool.Exec(ctx, `UPDATE draft_digests SET covered_until = $3, status = CASE WHEN day = $2 THEN 'sent' ELSE status END
			WHERE user_id = $1`, userID, day, until); err != nil {
			return fmt.Errorf("mark digest sent: %w", err)
		}
		return nil
	case errors.Is(err, email.ErrAddressMarked):
		_, err := moveDigest(ctx, w.pool, userID, day, "sending", "skipped")
		return err
	case errors.Is(err, email.ErrUnconfirmed):
		slog.WarnContext(ctx, "digest not confirmed", "event", "email.digest_not_confirmed", "user_id", userID, "err", err)
		return nil
	}
	next := "queued"
	if job.Attempt >= job.MaxAttempts {
		next = "failed"
	}
	if _, merr := moveDigest(ctx, w.pool, userID, day, "sending", next); merr != nil {
		return errors.Join(err, merr)
	}
	return err
}

// claimTx writes the digest of a day and takes it from 'queued' to 'sending', or
// returns no message when there is none to send. It returns with the message up to
// when it lists drafts. The person's account and choices stay locked until tx ends,
// so that nobody loses a permission between the look at it and the claim.
func (w *DigestMailWorker) claimTx(ctx context.Context, tx pgx.Tx, job *river.Job[DigestMailArgs], day time.Time) (*email.Message, time.Time, error) {
	var (
		wanted     bool
		sending    bool
		since      *time.Time
		until      time.Time
		start, end *int16
		tz         string
	)
	u := auth.User{ID: job.Args.UserID}
	// A statement that waits for a lock still reads other rows as they were before
	// the wait, so the locks come first and on their own.
	for _, lock := range []string{
		`SELECT 1 FROM users WHERE id = $1 FOR SHARE`,
		`SELECT 1 FROM notification_preferences WHERE user_id = $1 FOR SHARE`,
	} {
		if _, err := tx.Exec(ctx, lock, u.ID); err != nil {
			return nil, until, fmt.Errorf("lock the person of a digest: %w", err)
		}
	}
	err := tx.QueryRow(ctx, `
		SELECT u.email, `+auth.RoleColumn("u.role")+`, NOT u.can_publish, d.covered_until, p.quiet_start, p.quiet_end, COALESCE(p.time_zone, 'UTC'),
			u.deactivated_at IS NULL AND COALESCE(p.email_enabled AND (p.email_events ->> $3)::boolean, false)
				AND NOT EXISTS (SELECT 1 FROM email_settings WHERE $3 = ANY(events_off)),
			EXISTS (SELECT 1 FROM river_job WHERE kind = $4 AND state = 'running' AND id <> $5 AND args ->> 'user_id' = d.user_id::text)
		FROM draft_digests d
		JOIN users u ON u.id = d.user_id
		LEFT JOIN notification_preferences p ON p.user_id = d.user_id
		WHERE d.user_id = $1 AND d.day = $2 AND d.status = 'queued'`, u.ID, day, EventDraftsDigest, job.Args.Kind(), job.ID).
		Scan(&u.Email, u.ScanRole(), &u.PublishingWithdrawn, &since, &start, &end, &tz, &wanted, &sending)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, until, nil
	}
	if err != nil {
		return nil, until, fmt.Errorf("load digest: %w", err)
	}
	if !wanted {
		_, err := moveDigest(ctx, tx, u.ID, day, "queued", "skipped")
		return nil, until, err
	}
	if sending {
		// What that mail lists is only known once it has gone out.
		return nil, until, river.JobSnooze(time.Minute)
	}
	now, err := w.now(ctx, tx)
	if err != nil {
		return nil, until, fmt.Errorf("read the database's clock: %w", err)
	}
	if wait := quietFor(now, start, end, tz); wait > 0 {
		return nil, until, river.JobSnooze(wait)
	}
	// Before the drafts are read: afterwards it would miss a save that ended in
	// between, and no digest would list its draft.
	if until, err = periodEnd(ctx, tx, now); err != nil {
		return nil, until, err
	}
	drafts, total, err := w.drafts.AgentDrafts(ctx, tx, &u, since, until, digestLimit)
	if err != nil {
		return nil, until, fmt.Errorf("list agent drafts: %w", err)
	}
	if total == 0 {
		_, err := moveDigest(ctx, tx, u.ID, day, "queued", "skipped")
		return nil, until, err
	}
	mine, err := moveDigest(ctx, tx, u.ID, day, "queued", "sending")
	if err != nil || !mine {
		return nil, until, err
	}
	m := digestMessage(drafts, total, w.adminURL)
	m.To = u.Email
	return &m, until, nil
}

// periodEnd is up to when a digest written at now lists drafts. A save dates its
// draft with the start of its transaction, and the draft can be read only after
// the end, so the period stops where the oldest transaction that still runs
// began. What it leaves out is in the next digest. PostgreSQL shows the start of
// the transactions of the server's own role, which the sill command uses too.
func periodEnd(ctx context.Context, tx pgx.Tx, now time.Time) (end time.Time, err error) {
	err = tx.QueryRow(ctx, `SELECT LEAST($1, min(xact_start)) FROM pg_stat_activity
		WHERE datname = current_database() AND backend_type = 'client backend' AND pid <> pg_backend_pid()`, now.Add(-digestLag)).Scan(&end)
	if err != nil {
		return end, fmt.Errorf("find the oldest running transaction: %w", err)
	}
	return end, nil
}

// moveDigest takes the digest of a day from one state to another and reports
// whether it was in the first.
func moveDigest(ctx context.Context, q querier, userID uuid.UUID, day time.Time, from, to string) (bool, error) {
	tag, err := q.Exec(ctx, `UPDATE draft_digests SET status = $4
		WHERE user_id = $1 AND day = $2 AND status = $3`, userID, day, from, to)
	if err != nil {
		return false, fmt.Errorf("mark digest %s: %w", to, err)
	}
	return tag.RowsAffected() > 0, nil
}
