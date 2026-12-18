package settings

import (
	"context"
	"errors"
	"fmt"
	"regexp"

	"github.com/jackc/pgx/v5"

	"gocms/api/internal/db"
	"gocms/api/internal/deploy"
)

const AnalyticsProviderPlausible = "plausible"

var analyticsSiteIDRe = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)*$`)

// Analytics is the site's analytics connection. Nil provider and site id mean
// analytics is disconnected.
type Analytics struct {
	Provider     *string `json:"provider"`
	SiteID       *string `json:"site_id"`
	ShowHomeCard bool    `json:"show_home_card"`
}

// AnalyticsInput is the administrator-written analytics connection. A nil
// provider disconnects analytics.
type AnalyticsInput struct {
	Provider     *string `json:"provider"`
	SiteID       string  `json:"site_id"`
	ShowHomeCard bool    `json:"show_home_card"`
}

// PublicAnalytics is the part of the connection the renderer needs.
type PublicAnalytics struct {
	Provider string `json:"provider"`
	SiteID   string `json:"site_id"`
}

func (in *AnalyticsInput) normalize() error {
	if in.Provider == nil {
		in.SiteID = ""
		in.ShowHomeCard = false
		return nil
	}
	if *in.Provider != AnalyticsProviderPlausible {
		return ValidationError{Msg: "provider must be plausible", Field: "provider"}
	}
	if len(in.SiteID) > 253 || !analyticsSiteIDRe.MatchString(in.SiteID) {
		return ValidationError{Msg: "site_id must be a lowercase domain name without a scheme or path", Field: "site_id"}
	}
	return nil
}

func (s *Store) GetAnalytics(ctx context.Context) (Analytics, error) {
	var out Analytics
	err := s.pool.QueryRow(ctx, `SELECT analytics_provider, analytics_site_id, analytics_show_home_card FROM site_settings`).
		Scan(&out.Provider, &out.SiteID, &out.ShowHomeCard)
	if errors.Is(err, pgx.ErrNoRows) {
		return Analytics{}, nil
	}
	return out, err
}

// PutAnalytics replaces the analytics connection and queues the site purge in
// the same transaction. It adds one to analytics_revision on every call, and it
// locks the site_settings row before it touches integrations: the sync result
// takes the locks in the same order. A nil provider disconnects analytics.
func (s *Store) PutAnalytics(ctx context.Context, in AnalyticsInput) (Analytics, error) {
	if err := in.normalize(); err != nil {
		return Analytics{}, err
	}
	return db.InTx(ctx, s.pool, func(tx pgx.Tx) (Analytics, error) {
		if _, err := tx.Exec(ctx, `INSERT INTO site_settings (id, analytics_provider, analytics_site_id, analytics_show_home_card)
			VALUES (true, $1, $2, $3)
			ON CONFLICT (id) DO UPDATE SET analytics_provider = EXCLUDED.analytics_provider,
				analytics_site_id = EXCLUDED.analytics_site_id,
				analytics_show_home_card = EXCLUDED.analytics_show_home_card,
				analytics_revision = site_settings.analytics_revision + 1`,
			in.Provider, nullable(in.SiteID), in.ShowHomeCard); err != nil {
			return Analytics{}, err
		}
		if in.Provider == nil {
			if _, err := tx.Exec(ctx, `DELETE FROM integrations WHERE provider = 'analytics'`); err != nil {
				return Analytics{}, err
			}
		} else if _, err := tx.Exec(ctx, `INSERT INTO integrations (provider, status, summary, last_checked_at, updated_at)
			VALUES ('analytics', 'connected', $1, now(), now())
			ON CONFLICT (provider) DO UPDATE SET status = EXCLUDED.status,
				summary = EXCLUDED.summary, last_checked_at = EXCLUDED.last_checked_at, updated_at = now()`,
			"Plausible site "+in.SiteID); err != nil {
			return Analytics{}, err
		}
		if err := s.notify.PublicContentChangedTx(ctx, tx, []string{"site"}, deploy.ChangeFor(ctx, "Updated analytics settings")); err != nil {
			return Analytics{}, fmt.Errorf("queue publish: %w", err)
		}
		if in.Provider == nil {
			return Analytics{}, nil
		}
		provider := *in.Provider
		return Analytics{Provider: &provider, SiteID: &in.SiteID, ShowHomeCard: in.ShowHomeCard}, nil
	})
}
