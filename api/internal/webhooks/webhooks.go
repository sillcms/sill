// Package webhooks stores the endpoints that hear about public entry changes
// and delivers signed POSTs to them from River jobs queued in the content
// write's own transaction.
package webhooks

import (
	"context"
	"errors"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/botauth"
	"gocms/api/internal/content"
	"gocms/api/internal/db"
)

var ErrNotFound = db.NotFound("not found")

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

// Endpoint is a registered receiver. The secret is write-only.
type Endpoint struct {
	ID             uuid.UUID  `json:"id"`
	URL            string     `json:"url"`
	Events         []string   `json:"events"`
	CreatedAt      time.Time  `json:"created_at"`
	LastStatus     *int       `json:"last_status"`
	LastError      string     `json:"last_error"`
	LastDeliveryAt *time.Time `json:"last_delivery_at"`
}

type Input struct {
	URL    string   `json:"url"`
	Events []string `json:"events"`
	Secret string   `json:"secret"`
}

type Store struct {
	pool         *pgxpool.Pool
	allowPrivate bool
}

// NewStore refuses endpoint URLs on loopback, private and other non-public
// hosts unless allowPrivate is set for local development.
func NewStore(pool *pgxpool.Pool, allowPrivate bool) *Store {
	return &Store{pool: pool, allowPrivate: allowPrivate}
}

const cols = `id, url, events, created_at, last_status, last_error, last_delivery_at`

func scan(row pgx.Row) (Endpoint, error) {
	var e Endpoint
	err := row.Scan(&e.ID, &e.URL, &e.Events, &e.CreatedAt, &e.LastStatus, &e.LastError, &e.LastDeliveryAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return e, ErrNotFound
	}
	return e, err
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

func (s *Store) Create(ctx context.Context, in Input) (Endpoint, error) {
	events, err := in.validate(s.allowPrivate)
	if err != nil {
		return Endpoint{}, err
	}
	id, err := db.NewID()
	if err != nil {
		return Endpoint{}, err
	}
	return scan(s.pool.QueryRow(ctx, `INSERT INTO webhook_endpoints (id, url, events, secret)
		VALUES ($1, $2, $3, $4) RETURNING `+cols, id, in.URL, events, in.Secret))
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

// validate returns the events sorted and without duplicates.
func (in Input) validate(allowPrivate bool) ([]string, error) {
	u, err := url.Parse(in.URL)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || len(in.URL) > 2000 {
		return nil, ValidationError{Msg: "url must be an absolute https URL without credentials", Field: "url"}
	}
	if !allowPrivate && !publicHost(u.Hostname()) {
		return nil, ValidationError{Msg: "url must point to a public address", Field: "url"}
	}
	if len(in.Events) == 0 {
		return nil, ValidationError{Msg: "events must list at least one event", Field: "events"}
	}
	for _, ev := range in.Events {
		if !slices.Contains(Events, ev) {
			return nil, ValidationError{Msg: "events must be entry.published, entry.updated, entry.unpublished or entry.deleted", Field: "events"}
		}
	}
	if len(in.Secret) < 16 || len(in.Secret) > 256 {
		return nil, ValidationError{Msg: "secret must be 16 to 256 characters", Field: "secret"}
	}
	events := slices.Clone(in.Events)
	slices.Sort(events)
	return slices.Compact(events), nil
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
