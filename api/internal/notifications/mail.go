package notifications

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"

	"gocms/api/internal/email"
)

// Mailer delivers one email. Send returns an error when River should retry.
type Mailer interface {
	Send(ctx context.Context, m email.Message) error
}

// MailArgs sends one queued email_outbox row.
type MailArgs struct {
	OutboxID uuid.UUID `json:"outbox_id"`
	// IgnorePreferences sends the email also when the user or the site has turned
	// it off, and during the user's quiet hours.
	IgnorePreferences bool `json:"ignore_preferences,omitempty"`
}

func (MailArgs) Kind() string { return "notification_mail" }

func (MailArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{MaxAttempts: 10}
}

type MailWorker struct {
	river.WorkerDefaults[MailArgs]
	pool   *pgxpool.Pool
	mailer Mailer
	now    func() time.Time
}

func NewMailWorker(pool *pgxpool.Pool, mailer Mailer) *MailWorker {
	return &MailWorker{pool: pool, mailer: mailer, now: time.Now}
}

// Work sends the email unless it was already sent, or the user has since turned
// email off, or the site has for this event. During the user's quiet hours it
// snoozes the job until they end, which River does not count as an attempt.
// IgnorePreferences overrides all three, but not a mark on the address, which the
// mailer reports.
func (w *MailWorker) Work(ctx context.Context, job *river.Job[MailArgs]) error {
	var (
		status     string
		m          email.Message
		enabled    bool
		start, end *int16
		tz         string
	)
	err := w.pool.QueryRow(ctx, `
		SELECT o.status, o.to_address, o.subject, o.body, o.mail_key, o.mail_values,
			COALESCE(p.email_enabled, true) AND NOT EXISTS (
				SELECT 1 FROM email_settings e JOIN notifications n ON n.event = ANY(e.events_off)
				WHERE n.id = o.notification_id),
			p.quiet_start, p.quiet_end, COALESCE(p.time_zone, 'UTC')
		FROM email_outbox o
		LEFT JOIN notification_preferences p ON p.user_id = o.user_id
		WHERE o.id = $1`, job.Args.OutboxID).Scan(&status, &m.To, &m.Subject, &m.Text, &m.Key, &m.Values, &enabled, &start, &end, &tz)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("load outbox email: %w", err)
	}
	if status != "queued" {
		return nil
	}
	if !enabled && !job.Args.IgnorePreferences {
		return w.finish(ctx, job.Args.OutboxID, "cancelled", "")
	}
	if wait := quietFor(w.now(), start, end, tz); wait > 0 && !job.Args.IgnorePreferences {
		return river.JobSnooze(wait)
	}
	if err := w.mailer.Send(ctx, m); errors.Is(err, email.ErrAddressMarked) {
		return w.finish(ctx, job.Args.OutboxID, "cancelled", "")
	} else if err != nil {
		if job.Attempt >= job.MaxAttempts {
			if ferr := w.finish(ctx, job.Args.OutboxID, "failed", err.Error()); ferr != nil {
				return errors.Join(err, ferr)
			}
			return err
		}
		if _, uerr := w.pool.Exec(ctx, `UPDATE email_outbox SET attempts = attempts + 1, last_error = $2 WHERE id = $1`,
			job.Args.OutboxID, err.Error()); uerr != nil {
			return errors.Join(err, uerr)
		}
		return err
	}
	return w.finish(ctx, job.Args.OutboxID, "sent", "")
}

func (w *MailWorker) finish(ctx context.Context, id uuid.UUID, status, lastError string) error {
	_, err := w.pool.Exec(ctx, `
		UPDATE email_outbox SET status = $2, attempts = attempts + CASE WHEN $2 = 'cancelled' THEN 0 ELSE 1 END,
			last_error = $3, sent_at = CASE WHEN $2 = 'sent' THEN now() END
		WHERE id = $1`, id, status, lastError)
	if err != nil {
		return fmt.Errorf("update outbox email: %w", err)
	}
	return nil
}

// quietFor is how long the quiet hours from start to end in time zone tz still
// last at now: 0 outside of them, or when a person has none.
func quietFor(now time.Time, start, end *int16, tz string) time.Duration {
	if start == nil || end == nil {
		return 0
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		loc = time.UTC
	}
	until, quiet := quietUntil(now.In(loc), int(*start), int(*end))
	if !quiet {
		return 0
	}
	return until.Sub(now)
}

// quietUntil reports whether local falls inside the quiet window from start
// to end, in minutes after midnight, and when the window ends.
func quietUntil(local time.Time, start, end int) (time.Time, bool) {
	m := local.Hour()*60 + local.Minute()
	var quiet bool
	if start < end {
		quiet = m >= start && m < end
	} else {
		quiet = m >= start || m < end
	}
	if !quiet {
		return time.Time{}, false
	}
	y, mo, d := local.Date()
	until := time.Date(y, mo, d, end/60, end%60, 0, 0, local.Location())
	if !until.After(local) {
		until = time.Date(y, mo, d+1, end/60, end%60, 0, 0, local.Location())
	}
	return until, true
}
