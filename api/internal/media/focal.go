package media

import (
	"context"
	"encoding/json"
	"math"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/auth"
	"gocms/api/internal/themes"
)

// FocalPoint is the point of an image kept in view when it is cropped, from 0
// to 1 across and down from the top left.
type FocalPoint struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

// OptionalFocal is a JSON focal point field that tells an omitted value from
// null: Set is true when the field was present, and Point is nil when it was
// null, which resets the focal point to the centre.
type OptionalFocal struct {
	Set   bool
	Point *FocalPoint
	// Missing is true when the object lacked x or y.
	Missing bool
}

// UnmarshalJSON reads null or an object. An object missing x or y decodes
// with Missing set, so validation can reject it instead of storing 0.
func (o *OptionalFocal) UnmarshalJSON(b []byte) error {
	o.Set = true
	o.Point = nil
	o.Missing = false
	if string(b) == "null" {
		return nil
	}
	var raw struct {
		X *float64 `json:"x"`
		Y *float64 `json:"y"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	if raw.X == nil || raw.Y == nil {
		o.Missing = true
		return nil
	}
	o.Point = &FocalPoint{X: *raw.X, Y: *raw.Y}
	return nil
}

func validateFocal(o OptionalFocal) error {
	if o.Missing {
		return ValidationError{Msg: "focal_point needs both x and y", Field: "focal_point"}
	}
	p := o.Point
	if p == nil {
		return nil
	}
	in := func(v float64) bool { return !math.IsNaN(v) && v >= 0 && v <= 1 }
	if !in(p.X) || !in(p.Y) {
		return ValidationError{Msg: "focal_point x and y must be between 0 and 1", Field: "focal_point"}
	}
	return nil
}

// Use is one entry that shows a file, and where in the entry it does.
type Use struct {
	EntryID   uuid.UUID `json:"entry_id"`
	Title     string    `json:"title"`
	Type      string    `json:"type"`
	Lang      string    `json:"lang"`
	Status    string    `json:"status"`
	Slot      string    `json:"slot"`
	UpdatedAt time.Time `json:"updated_at"`
}

// maxUses bounds the usage list; the detail panel shows a count and the most
// recently changed entries, not every one.
const maxUses = 50

// ThemeUse is a theme option that names the file, by the names the admin shows.
type ThemeUse struct {
	Theme  string `json:"theme"`
	Option string `json:"option"`
}

// Usage is where a file is shown: the entries the caller may open, a count of
// the other entries that use it, which the caller may not see, and the themes
// that show it on every page while they are the site's theme.
type Usage struct {
	Uses     []Use      `json:"data"`
	Hidden   int        `json:"hidden"`
	Themes   []ThemeUse `json:"themes"`
	Settings []string   `json:"settings"`
}

// Usage lists the entries that show the file as their cover, in their
// body, as their share image or in a custom field, most recently changed
// first. Slot is "cover", "body", "share image" or "field", the first that
// applies. It reads media_references, which
// holds each entry's saved draft as well as its live row, so an edit saved
// but not yet published counts. Entries the user may not open in the admin (auth.CanAccessEntry),
// and every entry when the user lacks entries:read, are left out of Uses and
// counted in Hidden.
func (s *Store) Usage(ctx context.Context, id uuid.UUID, user *auth.User) (Usage, error) {
	var live bool
	var shareImage bool
	var siteIcon bool
	if err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM media WHERE id=$1 AND status='live'),
			EXISTS (SELECT 1 FROM site_settings WHERE seo_share_image_id=$1),
			EXISTS (SELECT 1 FROM site_settings WHERE site_icon_id=$1)`, id).Scan(&live, &shareImage, &siteIcon); err != nil {
		return Usage{}, err
	}
	if !live {
		return Usage{}, ErrNotFound
	}
	themeUses, err := s.themeUses(ctx, id)
	if err != nil {
		return Usage{}, err
	}
	// A caller without entries:read, such as a token scoped to media only,
	// sees every use as hidden: the entry API would not show it these entries.
	canRead := user != nil && user.Has(auth.CapEntriesRead)
	editAny := canRead && user.Has(auth.CapEntriesEditAny)
	var userID uuid.UUID
	if canRead {
		userID = user.ID
	}
	// Visible rows sort first, and the window count runs before LIMIT, so the
	// first row carries the hidden count even when no row is visible.
	rows, err := s.pool.Query(ctx, `WITH r AS (
			SELECT entry_id,min(CASE slot WHEN 'cover' THEN 1 WHEN 'body' THEN 2 WHEN 'share_image' THEN 3 ELSE 4 END) AS rank
			FROM media_references WHERE media_id=$1 GROUP BY entry_id
		), m AS (
			SELECT e.id,COALESCE(d.title,e.title) AS title,e.type,e.lang,e.status,
				GREATEST(e.updated_at,COALESCE(d.updated_at,e.updated_at)) AS updated_at,
				CASE r.rank WHEN 1 THEN 'cover' WHEN 2 THEN 'body' WHEN 3 THEN 'share image' ELSE 'field' END AS slot,
				COALESCE($3::boolean OR e.author_id=$4,false) AS visible
			FROM r JOIN entries e ON e.id=r.entry_id LEFT JOIN entry_drafts d ON d.entry_id=e.id
		)
		SELECT id,title,type,lang,status,updated_at,slot,visible,count(*) FILTER (WHERE NOT visible) OVER ()
		FROM m ORDER BY visible DESC,updated_at DESC,id LIMIT $2`, id, maxUses+1, editAny, userID)
	if err != nil {
		return Usage{}, err
	}
	defer rows.Close()
	out := Usage{Uses: []Use{}, Themes: themeUses, Settings: []string{}}
	if shareImage {
		out.Settings = append(out.Settings, "Default share image")
	}
	if siteIcon {
		out.Settings = append(out.Settings, "Site icon")
	}
	for rows.Next() {
		var u Use
		var visible bool
		if err := rows.Scan(&u.EntryID, &u.Title, &u.Type, &u.Lang, &u.Status, &u.UpdatedAt, &u.Slot, &visible, &out.Hidden); err != nil {
			return Usage{}, err
		}
		if visible && len(out.Uses) < maxUses {
			out.Uses = append(out.Uses, u)
		}
	}
	return out, rows.Err()
}

func (s *Store) themeUses(ctx context.Context, id uuid.UUID) ([]ThemeUse, error) {
	rows, err := s.pool.Query(ctx, `SELECT theme, option FROM theme_options WHERE media_id = $1 ORDER BY theme, option`, id)
	if err != nil {
		return nil, err
	}
	uses, err := pgx.CollectRows(rows, pgx.RowToStructByPos[ThemeUse])
	if err != nil {
		return nil, err
	}
	for i, use := range uses {
		// A theme that left the code keeps its options, and only its key is known.
		if theme, ok := themes.Find(use.Theme); ok {
			uses[i].Theme = theme.Name
			if option, ok := theme.Option(use.Option); ok {
				uses[i].Option = option.Label
			}
		}
	}
	return uses, nil
}
