package settings

import (
	"context"
	"slices"
)

// Setup is the first-run checklist one user sees on Home.
type Setup struct {
	Items     []SetupItem `json:"items"`
	Complete  bool        `json:"complete"`
	Dismissed bool        `json:"dismissed"`
	// HasHomepage reports whether the default language root serves a homepage:
	// a published chosen one, or the published page whose slug is "home".
	HasHomepage bool `json:"has_homepage"`
}

// SetupItem is one checklist step. Link is the admin path of the screen that
// does it, or nil while no admin screen does the step yet.
type SetupItem struct {
	Key  string  `json:"key"`
	Done bool    `json:"done"`
	Link *string `json:"link"`
}

// Setup reads the checklist for a user. Every item is site-wide except two_step,
// which is done when the user has a second step and left out while twoStep is nil:
// a limited token has no need to know. languages counts as done once the
// checklist is dismissed, since a one-language site has nothing to add.
func (s *Store) Setup(ctx context.Context, twoStep *bool) (Setup, error) {
	var siteAddress, languages, invite, analytics, firstPost, dismissed, homepage bool
	err := s.pool.QueryRow(ctx, `SELECT
			COALESCE((SELECT site_url <> '' FROM site_settings), false),
			EXISTS (SELECT 1 FROM languages WHERE is_default) AND (SELECT count(*) FROM languages WHERE active) > 1,
			(SELECT count(*) FROM users WHERE deactivated_at IS NULL) > 1
				OR EXISTS (SELECT 1 FROM user_invites WHERE used_at IS NULL AND revoked_at IS NULL AND expires_at > now()),
			EXISTS (SELECT 1 FROM integrations WHERE provider = 'analytics' AND status = 'connected'),
			EXISTS (SELECT 1 FROM entries WHERE type = 'post' AND status = 'published'),
			COALESCE((SELECT setup_dismissed_at IS NOT NULL FROM site_settings), false),
			EXISTS (
				SELECT 1 FROM entries e
				WHERE e.lang = (SELECT code FROM languages WHERE is_default) AND e.status = 'published' AND e.type = ANY($1)
					AND (e.id = (SELECT home_entry_id FROM site_language_settings WHERE lang = e.lang)
						OR ($2 AND e.type = 'page' AND e.slug = 'home'))
			)`, s.model.PageTypeKeys(), slices.Contains(s.model.PageTypeKeys(), "page")).
		Scan(&siteAddress, &languages, &invite, &analytics, &firstPost, &dismissed, &homepage)
	if err != nil {
		return Setup{}, err
	}
	out := Setup{Dismissed: dismissed, HasHomepage: homepage, Items: []SetupItem{
		{Key: "site_address", Done: siteAddress, Link: new("/settings")},
		{Key: "languages", Done: languages || dismissed, Link: new("/settings/languages")},
		{Key: "invite", Done: invite, Link: new("/users?tab=invites")},
		{Key: "analytics", Done: analytics, Link: new("/integrations")},
		{Key: "first_post", Done: firstPost, Link: new("/entries")},
	}}
	if twoStep != nil {
		out.Items = slices.Insert(out.Items, 2, SetupItem{Key: "two_step", Done: *twoStep, Link: new("/account/security")})
	}
	out.Complete = true
	for _, it := range out.Items {
		out.Complete = out.Complete && it.Done
	}
	return out, nil
}

// DismissSetup hides the setup checklist for every user of the site. It does
// not change the public site, so nothing is republished.
func (s *Store) DismissSetup(ctx context.Context) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO site_settings (id, setup_dismissed_at) VALUES (true, now())
		ON CONFLICT (id) DO UPDATE SET setup_dismissed_at = COALESCE(site_settings.setup_dismissed_at, EXCLUDED.setup_dismissed_at)`)
	return err
}
