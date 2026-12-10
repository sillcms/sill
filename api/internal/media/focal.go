package media

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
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
}

func (o *OptionalFocal) UnmarshalJSON(b []byte) error {
	o.Set = true
	o.Point = nil
	if string(b) == "null" {
		return nil
	}
	return json.Unmarshal(b, &o.Point)
}

func validateFocal(p *FocalPoint) error {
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

// Usage lists the entries that show the file as their cover, in their body or
// as their share image, most recently changed first. Slot is "cover", "body"
// or "share image", the first that applies. It reads saved entries, not
// unsaved drafts.
func (s *Store) Usage(ctx context.Context, id uuid.UUID) ([]Use, error) {
	var key string
	err := s.pool.QueryRow(ctx, `SELECT storage_key FROM media WHERE id=$1 AND status='live'`, id).Scan(&key)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	path := "/media/" + key
	rows, err := s.pool.Query(ctx, `SELECT e.id,e.title,e.type,e.lang,e.status,e.updated_at,
			CASE WHEN e.cover_media_id=$1 THEN 'cover'
				WHEN strpos(e.body::text,$2)>0 THEN 'body'
				ELSE 'share image' END
		FROM entries e
		WHERE e.cover_media_id=$1 OR strpos(e.body::text,$2)>0 OR strpos(COALESCE(e.seo->>'og_image',''),$2)>0
		ORDER BY e.updated_at DESC,e.id LIMIT $3`, id, path, maxUses)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	uses := []Use{}
	for rows.Next() {
		var u Use
		if err := rows.Scan(&u.EntryID, &u.Title, &u.Type, &u.Lang, &u.Status, &u.UpdatedAt, &u.Slot); err != nil {
			return nil, err
		}
		uses = append(uses, u)
	}
	return uses, rows.Err()
}
