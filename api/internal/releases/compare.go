package releases

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/db"
)

// Version is the text of one version of an entry.
type Version struct {
	Title   string          `json:"title"`
	Excerpt string          `json:"excerpt"`
	Body    json.RawMessage `json:"body"`
}

// Comparison puts an entry's pinned version next to its latest one: the
// working draft of a live entry, or the entry itself before it is live.
type Comparison struct {
	EntryID         uuid.UUID `json:"entry_id"`
	ChangedSincePin bool      `json:"changed_since_pin"`
	Pinned          Version   `json:"pinned"`
	Latest          Version   `json:"latest"`
}

// Compare returns the pinned and latest text of entryID in the release. u must
// be able to read the entry, or it is content.ErrForbidden.
func (s *Store) Compare(ctx context.Context, releaseID, entryID uuid.UUID, u *auth.User) (Comparison, error) {
	var c Comparison
	var authorID *uuid.UUID
	err := s.pool.QueryRow(ctx, `SELECT e.author_id, re.title, re.excerpt, re.body,
			(e.version <> re.pinned_version OR e.terms_version <> re.pinned_terms_version)
		FROM release_entries re JOIN entries e ON e.id = re.entry_id
		WHERE re.release_id = $1 AND re.entry_id = $2`, releaseID, entryID).
		Scan(&authorID, &c.Pinned.Title, &c.Pinned.Excerpt, &c.Pinned.Body, &c.ChangedSincePin)
	if errors.Is(err, pgx.ErrNoRows) {
		return Comparison{}, ErrNotFound
	}
	if err != nil {
		return Comparison{}, err
	}
	if !auth.CanAccessEntry(u, authorID) {
		return Comparison{}, content.ErrForbidden
	}
	latest, err := s.content.GetForEdit(ctx, entryID)
	if err != nil {
		return Comparison{}, err
	}
	c.EntryID = entryID
	c.Latest = Version{Title: latest.Title, Excerpt: latest.Excerpt, Body: latest.Body}
	return c, nil
}

// Use chooses which version of an entry the release publishes. "latest"
// re-pins the entry to its latest version. "pinned" keeps the pinned content
// and accepts the entry's changes since: the release then publishes the pin,
// and the newer working draft stays as the entry's working draft. u must be
// able to edit the entry.
func (s *Store) Use(ctx context.Context, releaseID, entryID uuid.UUID, use string, u *auth.User) (Release, error) {
	if use != "latest" && use != "pinned" {
		return Release{}, ValidationError{Msg: `use must be "latest" or "pinned"`, Field: "use"}
	}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var status string
		err := tx.QueryRow(ctx, `SELECT status FROM releases WHERE id = $1 FOR UPDATE`, releaseID).Scan(&status)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if status != "open" && status != "scheduled" {
			return db.Conflict("the version can be chosen only in an open or scheduled release")
		}
		var inRelease bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM release_entries WHERE release_id = $1 AND entry_id = $2)`,
			releaseID, entryID).Scan(&inRelease); err != nil {
			return err
		}
		if !inRelease {
			return ErrNotFound
		}
		entry, err := s.content.GetForEditTx(ctx, tx, entryID)
		if err != nil {
			return err
		}
		if u == nil || !auth.CanEditEntry(u, entry.AuthorID, entry.Status) {
			return content.ErrForbidden
		}
		var termsVersion int
		if err := tx.QueryRow(ctx, `SELECT terms_version FROM entries WHERE id = $1`, entryID).Scan(&termsVersion); err != nil {
			return err
		}
		if use == "pinned" {
			_, err = tx.Exec(ctx, `UPDATE release_entries SET pinned_version = $3, pinned_terms_version = $4
				WHERE release_id = $1 AND entry_id = $2`, releaseID, entryID, entry.Version, termsVersion)
		} else {
			kind := "new"
			if entry.Status == "published" {
				kind = "update"
			}
			_, err = tx.Exec(ctx, `UPDATE release_entries SET kind = $3, pinned_version = $4, pinned_terms_version = $5,
				title = $6, slug = $7, body = $8, seo = $9, cover_media_id = $10, excerpt = $11
				WHERE release_id = $1 AND entry_id = $2`,
				releaseID, entryID, kind, entry.Version, termsVersion, entry.Title, entry.Slug, entry.Body, entry.SEO, entry.CoverMediaID, entry.Excerpt)
		}
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE releases SET updated_at = now() WHERE id = $1`, releaseID)
		return err
	})
	if err != nil {
		return Release{}, err
	}
	return s.Get(ctx, releaseID, u)
}

// CheckPreview reports whether u may share a preview of the whole release: u
// must be able to publish every entry in it, or be its author and able to edit
// it, as for an entry's own share link. An empty release has nothing to show.
func (s *Store) CheckPreview(ctx context.Context, releaseID uuid.UUID, u *auth.User) error {
	if _, err := s.Get(ctx, releaseID, nil); err != nil {
		return err
	}
	rows, err := s.pool.Query(ctx, `SELECT e.author_id, e.status FROM release_entries re
		JOIN entries e ON e.id = re.entry_id WHERE re.release_id = $1`, releaseID)
	if err != nil {
		return err
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		var authorID *uuid.UUID
		var status string
		if err := rows.Scan(&authorID, &status); err != nil {
			return err
		}
		n++
		isAuthor := u != nil && authorID != nil && *authorID == u.ID
		if !auth.CanPublishEntry(u, authorID) && (!isAuthor || !auth.CanEditEntry(u, authorID, status)) {
			return content.ErrForbidden
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if n == 0 {
		return db.Conflict("the release has no entries to preview")
	}
	return nil
}

// PreviewEntries returns every entry in the release as it will look once the
// release is published: the pinned content over the entry.
func (s *Store) PreviewEntries(ctx context.Context, releaseID uuid.UUID) ([]content.Entry, error) {
	rows, err := s.pool.Query(ctx, `SELECT re.entry_id, re.title, re.slug, re.body, re.seo, re.cover_media_id, re.excerpt
		FROM release_entries re WHERE re.release_id = $1 ORDER BY re.added_at, re.entry_id`, releaseID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type pin struct {
		id        uuid.UUID
		title     string
		slug      string
		body, seo json.RawMessage
		cover     *uuid.UUID
		excerpt   string
	}
	var pins []pin
	for rows.Next() {
		var p pin
		if err := rows.Scan(&p.id, &p.title, &p.slug, &p.body, &p.seo, &p.cover, &p.excerpt); err != nil {
			return nil, err
		}
		pins = append(pins, p)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	entries := make([]content.Entry, 0, len(pins))
	for _, p := range pins {
		e, err := s.content.GetForEdit(ctx, p.id)
		if err != nil {
			return nil, err
		}
		if e.Status == "trash" {
			continue
		}
		e.Title, e.Slug, e.Body, e.SEO, e.CoverMediaID, e.Excerpt = p.title, p.slug, p.body, p.seo, p.cover, p.excerpt
		entries = append(entries, e)
	}
	return entries, nil
}
