// Package notifications keeps each user's in-app notifications and their
// delivery preferences, and queues the matching emails in email_outbox. It also
// sends the daily digest of the drafts that agents left.
package notifications

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"
	_ "time/tzdata" // the runtime image ships no zoneinfo, and time_zone is validated against it

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"gocms/api/internal/adminevents"
	"gocms/api/internal/db"
	"gocms/api/internal/email"
	"gocms/api/internal/mailtexts"
)

// EventTokenExpiring tells a user that one of their API tokens expires
// within auth.TokenExpiryReminder.
const EventTokenExpiring = "token.expiring"

// EventInviteRenewal tells an inviter that the invitee of an expired invite
// asked for a new one.
const EventInviteRenewal = "invite.renewal_requested"

// EventSignInAlert tells a user about a run of failed sign-ins on their account.
const EventSignInAlert = "sign_in.suspicious"

// EventDraftsDigest is the daily email about the drafts that agents left for
// review. It has no notification in the admin.
const EventDraftsDigest = "drafts.digest"

// Events lists every event a user can turn email on or off for.
var Events = []string{EventTokenExpiring, EventDraftsDigest}

// optInEvents are the Events that send email only to users who turned them on.
var optInEvents = []string{EventDraftsDigest}

// SiteEvents lists every event the site can turn email off for. EventSignInAlert
// is not one: it is about the safety of an account.
var SiteEvents = []string{EventTokenExpiring, EventInviteRenewal, EventDraftsDigest}

// ErrUserOnly refuses to change a preference with a credential that may not make
// that choice for the user.
var ErrUserOnly = errors.New("only the user can change this preference")

// maxMarkIDs caps how many notifications one PATCH can name.
const maxMarkIDs = 100

// ValidationError is safe to show to API callers.
type ValidationError struct {
	Msg   string
	Field string
}

func (e ValidationError) Error() string           { return e.Msg }
func (e ValidationError) ValidationField() string { return e.Field }

type Notification struct {
	ID        uuid.UUID  `json:"id"`
	Event     string     `json:"event"`
	Title     string     `json:"title"`
	Body      string     `json:"body"`
	Link      string     `json:"link"`
	ReadAt    *time.Time `json:"read_at"`
	CreatedAt time.Time  `json:"created_at"`
}

// New describes a notification to create. Link is an admin path such as
// /tokens. A non-empty DedupeKey makes Notify skip the in-app notification
// when the user already has one with that key; its email is still queued
// if none was queued before, such as when email was off at the time.
type New struct {
	Event     string
	Title     string
	Body      string
	Link      string
	DedupeKey string
	// ignorePreferences sends the email even when the user has turned email off,
	// and during their quiet hours.
	ignorePreferences bool
	// mailKey and values are those of the email in mailtexts, but for its link.
	mailKey string
	values  mailtexts.Values
}

// fromMail words the notification of event as its email, without the link: the
// admin shows link on its own.
func fromMail(m *mailtexts.Mail, event, link string, values mailtexts.Values) New {
	title, text := m.BuiltIn(values)
	return New{Event: event, Title: title, Body: strings.TrimSpace(text), Link: link, mailKey: m.Key, values: values}
}

// InviteRenewal tells an inviter that invitee asked for a new invite.
func InviteRenewal(invitee string) New {
	return fromMail(mailtexts.InviteRenewal, EventInviteRenewal, "/users?tab=invites", mailtexts.Values{"invitee": invitee})
}

type jobInserter interface {
	InsertTx(ctx context.Context, tx pgx.Tx, args river.JobArgs, opts *river.InsertOpts) (*rivertype.JobInsertResult, error)
}

type Store struct {
	pool     *pgxpool.Pool
	adminURL string
	jobs     jobInserter
}

// NewStore keeps notifications in pool. Email links point at adminURL.
func NewStore(pool *pgxpool.Pool, adminURL string) *Store {
	return &Store{pool: pool, adminURL: strings.TrimRight(adminURL, "/")}
}

// SetEmailJobs turns on email: Notify then queues an email for each
// notification the user wants by email. Without it only in-app
// notifications are kept.
func (s *Store) SetEmailJobs(jobs jobInserter) {
	s.jobs = jobs
}

// Notify records n for userID inside tx and, when email is on and neither the
// user nor the site has turned it off for n.Event, queues the email in the same
// transaction. It reports whether a notification was created.
func (s *Store) Notify(ctx context.Context, tx pgx.Tx, userID uuid.UUID, n New) (bool, error) {
	var dedupe *string
	if n.DedupeKey != "" {
		dedupe = &n.DedupeKey
	}
	id, err := db.NewID()
	if err != nil {
		return false, err
	}
	tag, err := tx.Exec(ctx, `
		INSERT INTO notifications (id, user_id, event, title, body, link, dedupe_key)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (user_id, dedupe_key) DO NOTHING`,
		id, userID, n.Event, n.Title, n.Body, n.Link, dedupe)
	if err != nil {
		return false, fmt.Errorf("insert notification: %w", err)
	}
	if tag.RowsAffected() == 0 {
		if dedupe == nil || s.jobs == nil {
			return false, nil
		}
		err := tx.QueryRow(ctx, `
			SELECT id FROM notifications
			WHERE user_id = $1 AND dedupe_key = $2`, userID, *dedupe).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		if err != nil {
			return false, fmt.Errorf("find unmailed notification: %w", err)
		}
		return false, s.queueEmail(ctx, tx, id, userID, n)
	}
	if err := adminevents.Publish(ctx, tx, adminevents.Event{
		Type:   adminevents.TypeNotification,
		UserID: &userID,
	}); err != nil {
		return false, err
	}
	if s.jobs == nil {
		return true, nil
	}
	return true, s.queueEmail(ctx, tx, id, userID, n)
}

// message writes the email for n, with its link under adminURL.
func (n New) message(adminURL string) email.Message {
	text := n.Body
	if n.Link != "" {
		text += "\n\n" + adminURL + n.Link
	}
	values := mailtexts.Values{}
	maps.Copy(values, n.values)
	values["link"] = adminURL + n.Link
	return email.Message{Subject: n.Title, Text: text, Key: n.mailKey, Values: values}
}

// queueEmail queues the email for notification id when the site sends mail for
// n.Event and the user wants it, or n ignores that choice.
func (s *Store) queueEmail(ctx context.Context, tx pgx.Tx, id, userID uuid.UUID, n New) error {
	m := n.message(s.adminURL)
	outboxID, err := db.NewID()
	if err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `
		INSERT INTO email_outbox (id, user_id, notification_id, to_address, subject, body, mail_key, mail_values)
		SELECT $1, u.id, $2, u.email, $3, $4, $8, $9
		FROM users u
		LEFT JOIN notification_preferences p ON p.user_id = u.id
		WHERE u.id = $5 AND u.deactivated_at IS NULL
			AND ($7 OR COALESCE(p.email_enabled, true)
				AND COALESCE((p.email_events ->> $6)::boolean, true)
				AND NOT EXISTS (SELECT 1 FROM email_settings WHERE $6 = ANY(events_off)))
		ON CONFLICT (notification_id) DO NOTHING`,
		outboxID, id, m.Subject, m.Text, userID, n.Event, n.ignorePreferences, m.Key, m.Values)
	if err != nil {
		return fmt.Errorf("queue notification email: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return nil
	}
	if _, err := s.jobs.InsertTx(ctx, tx, MailArgs{OutboxID: outboxID, IgnorePreferences: n.ignorePreferences}, nil); err != nil {
		return fmt.Errorf("enqueue notification email: %w", err)
	}
	return nil
}

// Page is one page of a user's notifications with their unread total.
type Page struct {
	Items       []Notification `json:"items"`
	UnreadCount int            `json:"unread_count"`
}

// List returns userID's notifications, newest first.
func (s *Store) List(ctx context.Context, userID uuid.UUID, unreadOnly bool, limit, offset int) (Page, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, event, title, body, link, read_at, created_at
		FROM notifications
		WHERE user_id = $1 AND (NOT $2 OR read_at IS NULL)
		ORDER BY created_at DESC, id DESC
		LIMIT $3 OFFSET $4`, userID, unreadOnly, limit, offset)
	if err != nil {
		return Page{}, fmt.Errorf("list notifications: %w", err)
	}
	items, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Notification])
	if err != nil {
		return Page{}, fmt.Errorf("list notifications: %w", err)
	}
	unread, err := s.UnreadCount(ctx, userID)
	if err != nil {
		return Page{}, err
	}
	return Page{Items: items, UnreadCount: unread}, nil
}

func (s *Store) UnreadCount(ctx context.Context, userID uuid.UUID) (int, error) {
	var n int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM notifications WHERE user_id = $1 AND read_at IS NULL`, userID).Scan(&n); err != nil {
		return 0, fmt.Errorf("count unread notifications: %w", err)
	}
	return n, nil
}

// MarkRead names the notifications to mark read: IDs, or every one with All.
type MarkRead struct {
	IDs []uuid.UUID `json:"ids"`
	All bool        `json:"all"`
}

// MarkRead marks userID's notifications read and returns the unread count
// left. IDs that belong to someone else are ignored.
func (s *Store) MarkRead(ctx context.Context, userID uuid.UUID, in MarkRead) (int, error) {
	switch {
	case in.All && len(in.IDs) > 0:
		return 0, ValidationError{Msg: "send either ids or all, not both", Field: "ids"}
	case !in.All && len(in.IDs) == 0:
		return 0, ValidationError{Msg: "ids must list at least one notification, or set all to true", Field: "ids"}
	case len(in.IDs) > maxMarkIDs:
		return 0, ValidationError{Msg: fmt.Sprintf("ids allows at most %d notifications", maxMarkIDs), Field: "ids"}
	}
	if _, err := s.pool.Exec(ctx, `
		UPDATE notifications SET read_at = now()
		WHERE user_id = $1 AND read_at IS NULL AND ($2 OR id = ANY($3))`,
		userID, in.All, in.IDs); err != nil {
		return 0, fmt.Errorf("mark notifications read: %w", err)
	}
	return s.UnreadCount(ctx, userID)
}

// Preferences are how a user wants to hear about events. Events has every
// known event, true when it may send email. Without QuietHours email goes
// out at any time.
type Preferences struct {
	EmailEnabled bool            `json:"email_enabled"`
	Events       map[string]bool `json:"events"`
	QuietHours   *QuietHours     `json:"quiet_hours"`
	// named holds the events a decoded body set, and "email_enabled" and
	// "quiet_hours" when it set those.
	named map[string]bool
}

// QuietHours hold email from Start until End, as HH:MM local times in
// TimeZone. A window that ends before it starts runs past midnight.
type QuietHours struct {
	Start    string `json:"start"`
	End      string `json:"end"`
	TimeZone string `json:"time_zone"`
}

// sentQuietHours tells quiet hours that a body leaves out from null.
type sentQuietHours struct {
	value *QuietHours
	sent  bool
}

func (q *sentQuietHours) UnmarshalJSON(raw []byte) error {
	q.sent = true
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	return dec.Decode(&q.value)
}

var clockRe = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)

func defaultPreferences() Preferences {
	p := Preferences{EmailEnabled: true, Events: make(map[string]bool, len(Events))}
	for _, e := range Events {
		p.Events[e] = !slices.Contains(optInEvents, e)
	}
	return p
}

// DecodePreferences reads a full preferences body. An omitted field gets its
// default: email on, the drafts digest off, every other event on, no quiet hours.
func DecodePreferences(r io.Reader) (Preferences, error) {
	var w struct {
		EmailEnabled *bool           `json:"email_enabled"`
		Events       map[string]bool `json:"events"`
		QuietHours   sentQuietHours  `json:"quiet_hours"`
	}
	dec := json.NewDecoder(r)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&w); err != nil {
		return Preferences{}, ValidationError{Msg: "body must be a JSON object with email_enabled, events and quiet_hours"}
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return Preferences{}, ValidationError{Msg: "invalid JSON body"}
	}
	p := defaultPreferences()
	p.named = map[string]bool{"email_enabled": w.EmailEnabled != nil, "quiet_hours": w.QuietHours.sent}
	if w.EmailEnabled != nil {
		p.EmailEnabled = *w.EmailEnabled
	}
	for e, on := range w.Events {
		if !slices.Contains(Events, e) {
			return Preferences{}, ValidationError{Msg: fmt.Sprintf("unknown event %q", e), Field: "events"}
		}
		p.Events[e], p.named[e] = on, true
	}
	if q := w.QuietHours.value; q != nil {
		if !clockRe.MatchString(q.Start) || !clockRe.MatchString(q.End) {
			return Preferences{}, ValidationError{Msg: "quiet_hours start and end must be times such as 22:00", Field: "quiet_hours"}
		}
		if q.Start == q.End {
			return Preferences{}, ValidationError{Msg: "quiet_hours start and end must differ", Field: "quiet_hours"}
		}
		if q.TimeZone == "" {
			q.TimeZone = "UTC"
		}
		if _, err := time.LoadLocation(q.TimeZone); err != nil || q.TimeZone == "Local" {
			return Preferences{}, ValidationError{Msg: "quiet_hours time_zone must be an IANA time zone such as Europe/London", Field: "quiet_hours"}
		}
		p.QuietHours = q
	}
	return p, nil
}

func clockMinutes(hhmm string) int16 {
	t, _ := time.Parse("15:04", hhmm) // validated by clockRe
	return int16(t.Hour()*60 + t.Minute())
}

func clockString(minutes int16) string {
	return fmt.Sprintf("%02d:%02d", minutes/60, minutes%60)
}

// Preferences returns userID's preferences, or the defaults when none are
// saved.
func (s *Store) Preferences(ctx context.Context, userID uuid.UUID) (Preferences, error) {
	return loadPreferences(ctx, s.pool, userID, "")
}

// querier is a pool or a transaction.
type querier interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// loadPreferences reads userID's preferences. lock is empty or a locking clause.
func loadPreferences(ctx context.Context, q querier, userID uuid.UUID, lock string) (Preferences, error) {
	p := defaultPreferences()
	var saved map[string]bool
	var start, end *int16
	var tz string
	err := q.QueryRow(ctx, `
		SELECT email_enabled, email_events, quiet_start, quiet_end, time_zone
		FROM notification_preferences WHERE user_id = $1 `+lock, userID).Scan(&p.EmailEnabled, &saved, &start, &end, &tz)
	if errors.Is(err, pgx.ErrNoRows) {
		return p, nil
	}
	if err != nil {
		return Preferences{}, fmt.Errorf("load notification preferences: %w", err)
	}
	for e := range p.Events {
		if on, ok := saved[e]; ok {
			p.Events[e] = on
		}
	}
	if start != nil && end != nil {
		p.QuietHours = &QuietHours{Start: clockString(*start), End: clockString(*end), TimeZone: tz}
	}
	return p, nil
}

// PutPreferences replaces userID's preferences with p, which must come from
// DecodePreferences.
func (s *Store) PutPreferences(ctx context.Context, userID uuid.UUID, p Preferences) (Preferences, error) {
	return p, savePreferences(ctx, s.pool, userID, p)
}

// PutPreferencesScoped is PutPreferences for a token with chosen scopes. It may
// not decide about the opt-in emails, nor about what holds back the email on
// failed sign-ins: whether the user gets email, and their quiet hours. These stay
// as the user left them, and it returns ErrUserOnly when p names another value.
func (s *Store) PutPreferencesScoped(ctx context.Context, userID uuid.UUID, p Preferences) (Preferences, error) {
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// A row to lock, so that a choice the user makes meanwhile is not lost.
		if _, err := tx.Exec(ctx, `INSERT INTO notification_preferences (user_id) VALUES ($1) ON CONFLICT DO NOTHING`, userID); err != nil {
			return fmt.Errorf("lock notification preferences: %w", err)
		}
		saved, err := loadPreferences(ctx, tx, userID, "FOR UPDATE")
		if err != nil {
			return err
		}
		for _, e := range optInEvents {
			if p.named[e] && p.Events[e] != saved.Events[e] {
				return ErrUserOnly
			}
			p.Events[e] = saved.Events[e]
		}
		if p.named["email_enabled"] && p.EmailEnabled != saved.EmailEnabled ||
			p.named["quiet_hours"] && !reflect.DeepEqual(p.QuietHours, saved.QuietHours) {
			return ErrUserOnly
		}
		p.EmailEnabled, p.QuietHours = saved.EmailEnabled, saved.QuietHours
		return savePreferences(ctx, tx, userID, p)
	})
	return p, err
}

func savePreferences(ctx context.Context, q querier, userID uuid.UUID, p Preferences) error {
	changed := map[string]bool{}
	for e, on := range defaultPreferences().Events {
		if p.Events[e] != on {
			changed[e] = p.Events[e]
		}
	}
	var start, end *int16
	tz := "UTC"
	if q := p.QuietHours; q != nil {
		s, e := clockMinutes(q.Start), clockMinutes(q.End)
		start, end, tz = &s, &e, q.TimeZone
	}
	if _, err := q.Exec(ctx, `
		INSERT INTO notification_preferences (user_id, email_enabled, email_events, quiet_start, quiet_end, time_zone)
		VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT (user_id) DO UPDATE SET
			email_enabled = EXCLUDED.email_enabled, email_events = EXCLUDED.email_events,
			quiet_start = EXCLUDED.quiet_start, quiet_end = EXCLUDED.quiet_end,
			time_zone = EXCLUDED.time_zone, updated_at = now()`,
		userID, p.EmailEnabled, changed, start, end, tz); err != nil {
		return fmt.Errorf("save notification preferences: %w", err)
	}
	return nil
}
