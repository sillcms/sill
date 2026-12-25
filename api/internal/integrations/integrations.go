// Package integrations lists the providers the CMS can connect to and the
// last known state of each connection. It holds status only: credentials stay
// in each connector's own table and never reach this package.
package integrations

import (
	"context"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	StatusConnected    = "connected"
	StatusAttention    = "attention"
	StatusNotConnected = "not_connected"
)

// StaleAfter is how old a connected or attention status may be before the
// directory flags it as possibly out of date.
const StaleAfter = 24 * time.Hour

// ValidationError is safe to show to API callers.
type ValidationError struct {
	Msg   string
	Field string
}

func (e ValidationError) Error() string { return e.Msg }

// ValidationField names the input field the message belongs to, or "" when no
// single field is known. It marks the error as safe to show to API callers.
func (e ValidationError) ValidationField() string { return e.Field }

type Provider struct {
	Key         string `json:"provider"`
	Name        string `json:"name"`
	Category    string `json:"category"`
	Description string `json:"description"`
}

// Providers is the directory, in display order.
var Providers = []Provider{
	{Key: "analytics", Name: "Analytics", Category: "analytics", Description: "Count visits and show top pages on the Home dashboard."},
	{Key: "slack", Name: "Slack", Category: "messaging", Description: "Post publishing and review events to Slack channels."},
	{Key: "crowdin", Name: "Crowdin", Category: "translation", Description: "Send entries to Crowdin and receive finished translations."},
	{Key: "lokalise", Name: "Lokalise", Category: "translation", Description: "Send entries to Lokalise and receive finished translations."},
}

type Integration struct {
	Provider
	Status        string     `json:"status"`
	Summary       string     `json:"summary"`
	LastCheckedAt *time.Time `json:"last_checked_at"`
	// Stale is true when a connected or attention status was never checked or
	// was last checked more than StaleAfter ago.
	Stale bool `json:"stale"`
}

// Counts covers every provider, whatever the filter.
type Counts struct {
	Connected    int `json:"connected"`
	Attention    int `json:"attention"`
	NotConnected int `json:"not_connected"`
	Total        int `json:"total"`
}

// Webhooks counts the outgoing webhook endpoints and those switched off.
type Webhooks struct {
	Endpoints int `json:"endpoints"`
	Off       int `json:"off"`
}

type Directory struct {
	Items    []Integration `json:"items"`
	Counts   Counts        `json:"counts"`
	Webhooks Webhooks      `json:"webhooks"`
}

// Filter narrows Directory's items. Empty fields match everything.
type Filter struct {
	Status   string
	Category string
}

type Store struct {
	pool *pgxpool.Pool
}

func NewStore(pool *pgxpool.Pool) *Store {
	return &Store{pool: pool}
}

// Directory returns every provider with its stored status, or not_connected
// when none is stored, and the counts per status before filtering.
func (s *Store) Directory(ctx context.Context, f Filter) (Directory, error) {
	if f.Status != "" && f.Status != StatusConnected && f.Status != StatusAttention && f.Status != StatusNotConnected {
		return Directory{}, ValidationError{Msg: "status must be connected, attention or not_connected", Field: "status"}
	}
	if f.Category != "" && !slices.ContainsFunc(Providers, func(p Provider) bool { return p.Category == f.Category }) {
		return Directory{}, ValidationError{Msg: "unknown category", Field: "category"}
	}

	rows, err := s.pool.Query(ctx, `
		SELECT provider, status, summary, last_checked_at,
		       status <> 'not_connected' AND (last_checked_at IS NULL OR last_checked_at < now() - make_interval(secs => $1))
		FROM integrations`, StaleAfter.Seconds())
	if err != nil {
		return Directory{}, err
	}
	stored, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Integration, error) {
		var i Integration
		err := row.Scan(&i.Key, &i.Status, &i.Summary, &i.LastCheckedAt, &i.Stale)
		return i, err
	})
	if err != nil {
		return Directory{}, err
	}

	d := Directory{Items: []Integration{}}
	if err := s.pool.QueryRow(ctx, `SELECT count(*), count(disabled_at) FROM webhook_endpoints`).
		Scan(&d.Webhooks.Endpoints, &d.Webhooks.Off); err != nil {
		return Directory{}, err
	}
	for _, p := range Providers {
		item := Integration{Provider: p, Status: StatusNotConnected}
		if i := slices.IndexFunc(stored, func(i Integration) bool { return i.Key == p.Key }); i >= 0 {
			item.Status, item.Summary, item.LastCheckedAt, item.Stale = stored[i].Status, stored[i].Summary, stored[i].LastCheckedAt, stored[i].Stale
		}
		switch item.Status {
		case StatusConnected:
			d.Counts.Connected++
		case StatusAttention:
			d.Counts.Attention++
		default:
			d.Counts.NotConnected++
		}
		d.Counts.Total++
		if (f.Status == "" || f.Status == item.Status) && (f.Category == "" || f.Category == p.Category) {
			d.Items = append(d.Items, item)
		}
	}
	return d, nil
}
