// Package webhooks stores the endpoints that hear about public entry changes,
// delivers signed POSTs to them from River jobs queued in the content write's
// own transaction, and keeps a log of those deliveries.
package webhooks

import (
	"cmp"
	"context"
	"errors"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"

	"gocms/api/internal/botauth"
	"gocms/api/internal/content"
	"gocms/api/internal/db"
)

var ErrNotFound = db.NotFound("not found")

// ErrAddressHeld refuses a new address that queued deliveries would go to.
var ErrAddressHeld = errors.New("deliveries of this endpoint are queued or waiting and would go to the new address; changing it now also needs entries:read and entries:edit_any")

// ValidationError is safe to show to API callers.
type ValidationError struct {
	Msg   string
	Field string
}

func (e ValidationError) Error() string { return e.Msg }

// ValidationField names the input field the message belongs to, or "" when no
// single field is known. It marks the error as safe to show to API callers.
func (e ValidationError) ValidationField() string { return e.Field }

// Events lists every event an endpoint can subscribe to.
var Events = []string{content.EventPublished, content.EventUpdated, content.EventUnpublished, content.EventDeleted}

// EventTest is the event a test delivery carries. No endpoint subscribes to it.
const EventTest = "webhook.test"

// SecretOverlap is how long the replaced secret keeps signing after a rotation.
const SecretOverlap = 24 * time.Hour

// Why an endpoint is switched off.
const (
	DisabledManually  = "manual"
	DisabledByFailing = "failures"
)

// Endpoint is a registered receiver. It never carries the secret.
type Endpoint struct {
	ID   uuid.UUID `json:"id"`
	Name string    `json:"name"`
	URL  string    `json:"url"`
	// Events and Languages say what the endpoint hears about; no languages
	// means every language.
	Events         []string   `json:"events"`
	Languages      []string   `json:"languages"`
	Enabled        bool       `json:"enabled"`
	DisabledAt     *time.Time `json:"disabled_at"`
	DisabledReason string     `json:"disabled_reason"`
	// Waiting counts the events held back while the endpoint is switched off.
	Waiting        int        `json:"waiting"`
	CreatedAt      time.Time  `json:"created_at"`
	LastStatus     *int       `json:"last_status"`
	LastError      string     `json:"last_error"`
	LastDeliveryAt *time.Time `json:"last_delivery_at"`
	LastDurationMS *int       `json:"last_duration_ms"`
	// PreviousSecretExpiresAt is set while the secret before the last rotation
	// still signs.
	PreviousSecretExpiresAt *time.Time `json:"previous_secret_expires_at"`
}

// NewSecret is an endpoint with the secret the server just made for it, the
// only time it is shown.
type NewSecret struct {
	Endpoint
	Secret string `json:"secret,omitempty"`
}

// Changes is what an edit replaces.
type Changes struct {
	Name      string   `json:"name"`
	URL       string   `json:"url"`
	Events    []string `json:"events"`
	Languages []string `json:"languages"`
}

// Input registers an endpoint. The server makes the secret when it is empty.
type Input struct {
	Changes
	Secret string `json:"secret"`
}

type Store struct {
	pool         *pgxpool.Pool
	jobs         *river.Client[pgx.Tx]
	secrets      *Secrets
	allowPrivate bool
}

// NewStore refuses endpoint URLs on loopback, private and other non-public
// hosts unless allowPrivate is set for local development.
func NewStore(pool *pgxpool.Pool, jobs *river.Client[pgx.Tx], secrets *Secrets, allowPrivate bool) *Store {
	return &Store{pool: pool, jobs: jobs, secrets: secrets, allowPrivate: allowPrivate}
}

const cols = `id, name, url, events, languages, disabled_at, disabled_reason,
	(SELECT count(*) FROM webhook_deliveries d WHERE d.endpoint_id = webhook_endpoints.id AND d.status = 'waiting'),
	created_at, last_status, last_error, last_delivery_at, last_duration_ms,
	CASE WHEN previous_secret_expires_at > now() THEN previous_secret_expires_at END`

func scan(row pgx.Row) (Endpoint, error) {
	var e Endpoint
	err := row.Scan(&e.ID, &e.Name, &e.URL, &e.Events, &e.Languages, &e.DisabledAt, &e.DisabledReason,
		&e.Waiting, &e.CreatedAt, &e.LastStatus, &e.LastError, &e.LastDeliveryAt, &e.LastDurationMS,
		&e.PreviousSecretExpiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return e, ErrNotFound
	}
	e.Enabled = e.DisabledAt == nil
	return e, err
}

func get(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Endpoint, error) {
	return scan(tx.QueryRow(ctx, `SELECT `+cols+` FROM webhook_endpoints WHERE id = $1`, id))
}

// List returns endpoints oldest first; limit is clamped to 1..100 (default 50).
func (s *Store) List(ctx context.Context, limit, offset int) ([]Endpoint, error) {
	if limit <= 0 {
		limit = 50
	}
	limit = min(limit, 100)
	rows, err := s.pool.Query(ctx, `SELECT `+cols+` FROM webhook_endpoints ORDER BY created_at, id LIMIT $1 OFFSET $2`,
		limit, max(offset, 0))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Endpoint{}
	for rows.Next() {
		e, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *Store) Create(ctx context.Context, in Input) (NewSecret, error) {
	changes, err := s.validate(ctx, in.Changes)
	if err != nil {
		return NewSecret{}, err
	}
	secret, made := in.Secret, ""
	if secret == "" {
		if made, err = newSecret(); err != nil {
			return NewSecret{}, err
		}
		secret = made
	}
	if len(secret) < 16 || len(secret) > 256 {
		return NewSecret{}, ValidationError{Msg: "secret must be 16 to 256 characters", Field: "secret"}
	}
	id, err := db.NewID()
	if err != nil {
		return NewSecret{}, err
	}
	sealed, err := s.secrets.seal(id, secret)
	if err != nil {
		return NewSecret{}, err
	}
	e, err := scan(s.pool.QueryRow(ctx, `INSERT INTO webhook_endpoints (id, name, url, events, languages, secret_sealed)
		VALUES ($1, $2, $3, $4, $5, $6) RETURNING `+cols, id, changes.Name, changes.URL, changes.Events, changes.Languages, sealed))
	return NewSecret{Endpoint: e, Secret: made}, err
}

// Update replaces an endpoint's settings. Deliveries that are already queued go
// to the new URL, which shows their payload to whoever runs it. readsPayloads
// says whether the caller may read those; without it Update returns
// ErrAddressHeld instead of moving them.
func (s *Store) Update(ctx context.Context, id uuid.UUID, in Changes, readsPayloads bool) (Endpoint, error) {
	in, err := s.validate(ctx, in)
	if err != nil {
		return Endpoint{}, err
	}
	return db.InTx(ctx, s.pool, func(tx pgx.Tx) (Endpoint, error) {
		if !readsPayloads {
			if err := holdAddress(ctx, tx, id, in.URL); err != nil {
				return Endpoint{}, err
			}
		}
		return scan(tx.QueryRow(ctx, `UPDATE webhook_endpoints SET name = $2, url = $3, events = $4, languages = $5
			WHERE id = $1 RETURNING `+cols, id, in.Name, in.URL, in.Events, in.Languages))
	})
}

// holdAddress returns ErrAddressHeld when address differs from the endpoint's
// and an entry event has yet to be sent. A test event names no entry.
func holdAddress(ctx context.Context, tx pgx.Tx, id uuid.UUID, address string) error {
	var current string
	// Queuing a delivery takes a key share lock on this row, which only FOR UPDATE
	// keeps out.
	err := tx.QueryRow(ctx, `SELECT url FROM webhook_endpoints WHERE id = $1 FOR UPDATE`, id).Scan(&current)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil || current == address {
		return err
	}
	// A job queued before the log existed has no row until its first attempt.
	var queued bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM webhook_deliveries WHERE endpoint_id = $1 AND status IN ('pending', 'waiting') AND event <> $2)
		OR EXISTS (SELECT 1 FROM river_job WHERE kind = 'webhook_delivery' AND finalized_at IS NULL
			AND args @> jsonb_build_object('endpoint_id', $1::uuid) AND NOT args ? 'delivery_id')`, id, EventTest).Scan(&queued); err != nil {
		return err
	}
	if queued {
		return ErrAddressHeld
	}
	return nil
}

func (s *Store) Delete(ctx context.Context, id uuid.UUID) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM webhook_endpoints WHERE id = $1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// Disable switches an endpoint off. Its events wait until it is back on.
func (s *Store) Disable(ctx context.Context, id uuid.UUID) (Endpoint, error) {
	return scan(s.pool.QueryRow(ctx, `UPDATE webhook_endpoints SET disabled_at = coalesce(disabled_at, now()),
		disabled_reason = CASE WHEN disabled_at IS NULL THEN $2 ELSE disabled_reason END
		WHERE id = $1 RETURNING `+cols, id, DisabledManually))
}

// Enable switches an endpoint back on. sendWaiting queues the events that
// waited, oldest first; otherwise they are dropped, with those still queued from
// before, except test events. An endpoint that is on already is left as it is.
func (s *Store) Enable(ctx context.Context, id uuid.UUID, sendWaiting bool) (Endpoint, error) {
	return db.InTx(ctx, s.pool, func(tx pgx.Tx) (Endpoint, error) {
		// A worker that holds a delivery back has a share lock on this row, so
		// every delivery is either waiting by now or finds the endpoint on.
		tag, err := tx.Exec(ctx, `UPDATE webhook_endpoints SET disabled_at = NULL, disabled_reason = '', failures = 0, failing_since = NULL
			WHERE id = $1 AND disabled_at IS NOT NULL`, id)
		if err != nil {
			return Endpoint{}, err
		}
		if tag.RowsAffected() == 0 {
			return get(ctx, tx, id)
		}
		if !sendWaiting {
			if _, err := tx.Exec(ctx, `UPDATE webhook_deliveries SET status = 'dropped'
				WHERE endpoint_id = $1 AND status IN ('waiting', 'pending') AND event <> $2`, id, EventTest); err != nil {
				return Endpoint{}, err
			}
			return get(ctx, tx, id)
		}
		// The job that held back a delivery says whether someone had sent it again.
		// River keeps finished jobs for a day.
		rows, err := tx.Query(ctx, `UPDATE webhook_deliveries SET status = 'pending'
			WHERE endpoint_id = $1 AND status = 'waiting' RETURNING id, endpoint_id, event, payload,
				id IN (SELECT (args->>'delivery_id')::bigint FROM river_job
					WHERE kind = 'webhook_delivery' AND args @> jsonb_build_object('endpoint_id', $1::uuid, 'resent', true))`, id)
		if err != nil {
			return Endpoint{}, err
		}
		waiting, err := pgx.CollectRows(rows, pgx.RowToStructByPos[DeliverArgs])
		if err != nil {
			return Endpoint{}, err
		}
		slices.SortFunc(waiting, func(a, b DeliverArgs) int { return cmp.Compare(a.DeliveryID, b.DeliveryID) })
		if err := insertJobs(ctx, tx, s.jobs, waiting); err != nil {
			return Endpoint{}, err
		}
		return get(ctx, tx, id)
	})
}

// RotateSecret gives the endpoint a new secret. The one it replaces keeps
// signing for SecretOverlap. Rotating again before that ends replaces only the
// new secret: receivers still check with the old one.
func (s *Store) RotateSecret(ctx context.Context, id uuid.UUID) (NewSecret, error) {
	return db.InTx(ctx, s.pool, func(tx pgx.Tx) (NewSecret, error) {
		var plain, sealed, previous string
		err := tx.QueryRow(ctx, `SELECT secret, secret_sealed, CASE WHEN previous_secret_expires_at > now() THEN previous_secret_sealed ELSE '' END
			FROM webhook_endpoints WHERE id = $1 FOR NO KEY UPDATE`, id).Scan(&plain, &sealed, &previous)
		if errors.Is(err, pgx.ErrNoRows) {
			return NewSecret{}, ErrNotFound
		}
		if err != nil {
			return NewSecret{}, err
		}
		// A secret this server can't read can't sign either, so it gets no overlap.
		if _, err := s.secrets.open(id, "", previous); err != nil {
			previous = ""
		}
		if current, err := s.secrets.open(id, plain, sealed); previous == "" && err == nil {
			if previous, err = s.secrets.seal(id, current); err != nil {
				return NewSecret{}, err
			}
		}
		secret, err := newSecret()
		if err != nil {
			return NewSecret{}, err
		}
		if sealed, err = s.secrets.seal(id, secret); err != nil {
			return NewSecret{}, err
		}
		e, err := scan(tx.QueryRow(ctx, `UPDATE webhook_endpoints SET secret = '', secret_sealed = $2, previous_secret_sealed = $3::text,
			previous_secret_expires_at = CASE WHEN $3 <> '' THEN now() + make_interval(secs => $4) END
			WHERE id = $1 RETURNING `+cols, id, sealed, previous, SecretOverlap.Seconds()))
		return NewSecret{Endpoint: e, Secret: secret}, err
	})
}

// EndPreviousSecret makes the secret of the last rotation the only one that
// signs. It does nothing when no replaced secret signs any more.
func (s *Store) EndPreviousSecret(ctx context.Context, id uuid.UUID) error {
	tag, err := s.pool.Exec(ctx, `UPDATE webhook_endpoints SET previous_secret_sealed = '', previous_secret_expires_at = NULL WHERE id = $1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// validate returns the changes with the name trimmed and the events and
// languages sorted and without duplicates.
func (s *Store) validate(ctx context.Context, in Changes) (Changes, error) {
	in.Name = strings.TrimSpace(in.Name)
	if utf8.RuneCountInString(in.Name) > 100 {
		return in, ValidationError{Msg: "name must be at most 100 characters", Field: "name"}
	}
	u, err := url.Parse(in.URL)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || len(in.URL) > 2000 {
		return in, ValidationError{Msg: "url must be an absolute https URL without credentials", Field: "url"}
	}
	if !s.allowPrivate && !publicHost(u.Hostname()) {
		return in, ValidationError{Msg: "url must point to a public address", Field: "url"}
	}
	if len(in.Events) == 0 {
		return in, ValidationError{Msg: "events must list at least one event", Field: "events"}
	}
	for _, ev := range in.Events {
		if !slices.Contains(Events, ev) {
			return in, ValidationError{Msg: "events must be entry.published, entry.updated, entry.unpublished or entry.deleted", Field: "events"}
		}
	}
	in.Events, in.Languages = sortedSet(in.Events), sortedSet(in.Languages)
	var known int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM languages WHERE code = ANY($1)`, in.Languages).Scan(&known); err != nil {
		return in, err
	}
	if known != len(in.Languages) {
		return in, ValidationError{Msg: "languages must be codes of the site's languages", Field: "languages"}
	}
	return in, nil
}

// sortedSet never returns nil, which the array columns refuse.
func sortedSet(list []string) []string {
	out := append([]string{}, list...)
	slices.Sort(out)
	return slices.Compact(out)
}

// MaskURL keeps only the scheme and host of an endpoint's address.
func MaskURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return u.Scheme + "://" + u.Host + "/…"
}

// publicHost checks what can be known without DNS. A name that resolves to a
// non-public address is refused by the delivery client when it dials.
func publicHost(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if ip, err := netip.ParseAddr(host); err == nil {
		return botauth.IsPublicAddr(ip)
	}
	return host != "" && host != "localhost" && !strings.HasSuffix(host, ".localhost") && !numericIPv4Form(host)
}

// numericIPv4Form reports whether host is made only of decimal or 0x labels,
// such as 2130706433, 0x7f.1, 127.1 or 0177.0.0.1. Resolvers read these as
// IPv4 addresses, while netip accepts only the canonical dotted form.
func numericIPv4Form(host string) bool {
	for label := range strings.SplitSeq(host, ".") {
		digits, hex := label, "0123456789"
		if rest, ok := strings.CutPrefix(label, "0x"); ok {
			digits, hex = rest, "0123456789abcdef"
		}
		if strings.Trim(digits, hex) != "" {
			return false
		}
	}
	return true
}
