package emailsettings

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	netmail "net/mail"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"gocms/api/internal/db"
	"gocms/api/internal/email"
	"gocms/api/internal/mailtexts"
)

// WebhookPath is where the mail provider with the key after it sends its reports.
const WebhookPath = "/api/v1/admin/integrations/email/webhooks/"

const (
	// sentMailRetention is how long a report still finds the mail it is about.
	sentMailRetention = 30 * 24 * time.Hour
	// returnedShown is how long Failures lists a mail that came back. The job queue
	// keeps a mail that the mail server refused as long.
	returnedShown = 7 * 24 * time.Hour
	// testMail is the key of a test in place of the key of the mail it shows.
	testMail = "test"
)

var (
	// ErrNoWebhook refuses the report of an unknown provider and of one without a
	// signing secret.
	ErrNoWebhook = db.NotFound("not found")
	// ErrNotMarked is returned for a mark that does not exist, or no longer.
	ErrNotMarked = db.NotFound("marked address not found")
)

// Webhook is where one mail provider reports returned mail. SecretSet is false
// while the server's environment has no signing secret for it; the webhook then
// answers 404.
type Webhook struct {
	Provider  string `json:"provider"`
	Name      string `json:"name"`
	URL       string `json:"url"`
	SecretSet bool   `json:"secret_set"`
}

func (s *Store) webhooks() []Webhook {
	list := make([]Webhook, 0, len(email.Providers))
	for _, p := range email.Providers {
		list = append(list, Webhook{
			Provider: p.Key, Name: p.Name, URL: strings.TrimRight(s.cfg.AdminURL, "/") + WebhookPath + p.Key,
			SecretSet: s.cfg.WebhookSecrets[p.Key] != "",
		})
	}
	return list
}

// takesReports reports whether any provider can report returned mail.
func (s *Store) takesReports() bool {
	for _, p := range email.Providers {
		if s.cfg.WebhookSecrets[p.Key] != "" {
			return true
		}
	}
	return false
}

// deliver sends m and, while a provider can report on it, keeps to whom it went.
// It does so before the mail goes out, because a report can follow within
// milliseconds, and takes it back when the mail surely did not go out: a report
// must not mark an address that Sill has not mailed.
func (s *Store) deliver(ctx context.Context, m email.Message) error {
	if !s.takesReports() {
		return s.mailer.Send(ctx, m)
	}
	from, err := netmail.ParseAddress(m.From)
	if err != nil {
		return fmt.Errorf("parse sender: %w", err)
	}
	m.MessageID = email.NewMessageID(from.Address)
	s.note(ctx, `INSERT INTO sent_mails (message_id, mail_key, to_address) VALUES ($1, $2, $3)`, m.MessageID, m.Key, m.To)
	err = s.mailer.Send(ctx, m)
	if err != nil && !errors.Is(err, email.ErrUnconfirmed) {
		s.note(ctx, `DELETE FROM sent_mails WHERE message_id = $1`, m.MessageID)
	}
	return err
}

// note writes what deliver keeps. The mail matters more, so a failure is only logged.
func (s *Store) note(ctx context.Context, sql string, args ...any) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), noteTimeout)
	defer cancel()
	if _, err := s.pool.Exec(ctx, sql, args...); err != nil {
		slog.WarnContext(ctx, "sent mail not noted", "event", "email.sent_mail_not_noted", "err", err)
	}
}

// withheld reports whether m stays unsent because its address is marked. That
// concerns only mail that nobody is locked out without.
func (s *Store) withheld(ctx context.Context, m email.Message) (marked bool, err error) {
	if mail := mailtexts.Find(m.Key); mail == nil || mail.Group != mailtexts.Notice {
		return false, nil
	}
	if err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM marked_addresses WHERE address = lower($1))`, m.To).Scan(&marked); err != nil {
		return false, fmt.Errorf("look for a mark on the address: %w", err)
	}
	return marked, nil
}

// TakeReport stores what a provider's webhook request says about a mail and marks
// the address the mail went to. It returns ErrNoWebhook, email.ErrReportRefused or
// email.ErrReportUnreadable for a request that is no report. A report that came
// before, or about a mail that Sill did not send, changes nothing and is no error.
func (s *Store) TakeReport(ctx context.Context, provider string, header func(string) string, body []byte) error {
	var from email.Provider
	for _, p := range email.Providers {
		if p.Key == provider {
			from = p
		}
	}
	secret := s.cfg.WebhookSecrets[from.Key]
	if secret == "" {
		return ErrNoWebhook
	}
	r, err := email.ReadReport(from, secret, header, body, time.Now())
	if err != nil || r.Kind == "" {
		return err
	}
	id, err := db.NewID()
	if err != nil {
		return err
	}
	// The address has to be the recipient of the mail that is found, also when the
	// mail is found by its id. ON CONFLICT covers both a report that came before and
	// a second report of the same kind about one mail.
	marked, err := db.InTx(ctx, s.pool, func(tx pgx.Tx) (bool, error) {
		// Without the lock, two reports at once would both choose the latest mail.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('mail_reports:' || lower($1::text), 0))`, r.Recipient); err != nil {
			return false, err
		}
		// A newer report gives the mark another id, so that RemoveMark takes off only
		// the mark that its caller has seen.
		tag, err := tx.Exec(ctx, `
			WITH mail AS (
				SELECT s.message_id, lower(s.to_address) AS address FROM sent_mails s
				WHERE lower(s.to_address) = lower($2) AND s.sent_at > now() - make_interval(secs => $8)
					AND (s.message_id = $3 OR $4 AND NOT EXISTS (
						SELECT 1 FROM mail_reports r WHERE r.message_id = s.message_id AND r.kind = $5))
				ORDER BY s.message_id = $3 DESC, s.sent_at DESC LIMIT 1
			), stored AS (
				INSERT INTO mail_reports (id, message_id, kind, reason) SELECT $1, message_id, $5, $6 FROM mail
				ON CONFLICT DO NOTHING RETURNING message_id
			)
			INSERT INTO marked_addresses (id, address, kind, reason)
			SELECT $7, mail.address, $5, $6 FROM stored JOIN mail USING (message_id)
			ON CONFLICT (address) DO UPDATE SET id = EXCLUDED.id, kind = EXCLUDED.kind, reason = EXCLUDED.reason, marked_at = now()`,
			from.Key+":"+r.ID, r.Recipient, r.MessageID, r.ByRecipient, r.Kind, r.Reason, id, sentMailRetention.Seconds())
		return tag.RowsAffected() > 0, err
	})
	if err != nil {
		return fmt.Errorf("store mail report: %w", err)
	}
	if marked {
		slog.InfoContext(ctx, "address marked", "event", "email.address_marked", "provider", from.Key, "kind", r.Kind)
	}
	return nil
}

// Mark is an address that gets no notification mail, because a mail to it came
// back for good (Kind "returned") or its owner marked one as spam ("spam").
// Reason is what the provider gave, or empty. Address is nil only in WithoutAddress.
type Mark struct {
	ID       uuid.UUID `json:"id"`
	Address  *string   `json:"address"`
	Kind     string    `json:"kind"`
	Reason   string    `json:"reason"`
	MarkedAt time.Time `json:"marked_at"`
}

// WithoutAddress is m for a reader who may not see people's addresses. The reason
// goes too, because a provider often repeats the address in it.
func (m Mark) WithoutAddress() Mark {
	m.Address, m.Reason = nil, ""
	return m
}

// Marks lists the marked addresses, newest first, or only the mark of address when
// it is not empty.
func (s *Store) Marks(ctx context.Context, address string, limit, offset int) ([]Mark, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, address, kind, reason, marked_at FROM marked_addresses
		WHERE $1 = '' OR address = lower($1)
		ORDER BY marked_at DESC, id DESC LIMIT $2 OFFSET $3`, address, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("list marked addresses: %w", err)
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Mark])
	if err != nil {
		return nil, fmt.Errorf("list marked addresses: %w", err)
	}
	return list, nil
}

// RemoveMark lets notifications go to the address again. It returns ErrNotMarked
// for an unknown id.
func (s *Store) RemoveMark(ctx context.Context, id uuid.UUID) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM marked_addresses WHERE id = $1`, id)
	if err != nil {
		return fmt.Errorf("remove mark: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotMarked
	}
	return nil
}

type CleanupArgs struct{}

func (CleanupArgs) Kind() string { return "cleanup_sent_mails" }

func (CleanupArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{
		Queue: "deploy", MaxAttempts: 5,
		UniqueOpts: river.UniqueOpts{ByState: []rivertype.JobState{
			rivertype.JobStateAvailable, rivertype.JobStatePending, rivertype.JobStateRetryable,
			rivertype.JobStateRunning, rivertype.JobStateScheduled,
		}},
	}
}

type CleanupWorker struct {
	river.WorkerDefaults[CleanupArgs]
	pool *pgxpool.Pool
}

// NewCleanupWorker deletes the record of old mails, but of one that came back only
// once Failures no longer lists it. It leaves the marks. Of a report whose mail is
// gone it keeps only the id, without which TakeReport would take an old report that
// is sent again for one about a newer mail.
func NewCleanupWorker(pool *pgxpool.Pool) *CleanupWorker { return &CleanupWorker{pool: pool} }

func (w *CleanupWorker) Work(ctx context.Context, _ *river.Job[CleanupArgs]) error {
	if _, err := w.pool.Exec(ctx, `UPDATE mail_reports SET reason = ''
		WHERE reason <> '' AND received_at <= now() - make_interval(secs => $1)`, returnedShown.Seconds()); err != nil {
		return err
	}
	if _, err := w.pool.Exec(ctx, `DELETE FROM sent_mails s WHERE s.sent_at < now() - make_interval(secs => $1)
		AND NOT EXISTS (SELECT 1 FROM mail_reports r WHERE r.message_id = s.message_id AND r.received_at > now() - make_interval(secs => $2))`,
		sentMailRetention.Seconds(), returnedShown.Seconds()); err != nil {
		return err
	}
	_, err := w.pool.Exec(ctx, `UPDATE mail_reports SET kind = NULL, reason = '', received_at = NULL
		WHERE message_id IS NULL AND received_at IS NOT NULL`)
	return err
}

func CleanupPeriodicJob() *river.PeriodicJob {
	return river.NewPeriodicJob(river.PeriodicInterval(24*time.Hour), func() (river.JobArgs, *river.InsertOpts) {
		return CleanupArgs{}, nil
	}, &river.PeriodicJobOpts{RunOnStart: true})
}
