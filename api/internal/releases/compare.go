package releases

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"reflect"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/db"
)

// Version is the text, custom fields and comment state of one version of an entry.
type Version struct {
	Title          string          `json:"title"`
	Excerpt        string          `json:"excerpt"`
	Body           json.RawMessage `json:"body"`
	Fields         json.RawMessage `json:"fields"`
	CommentsClosed bool            `json:"comments_closed"`
}

// Comparison puts an entry's pinned version next to its latest one: the
// working draft of a live entry, or the entry itself before it is live.
type Comparison struct {
	EntryID            uuid.UUID `json:"entry_id"`
	ChangedSincePin    bool      `json:"changed_since_pin"`
	Pinned             Version   `json:"pinned"`
	Latest             Version   `json:"latest"`
	LiveCommentsClosed bool      `json:"live_comments_closed"`
	// TitleChanged, ExcerptChanged, BodyChanged, FieldsChanged and
	// CommentsClosedChanged say what differs between the two versions.
	TitleChanged          bool `json:"title_changed"`
	ExcerptChanged        bool `json:"excerpt_changed"`
	BodyChanged           bool `json:"body_changed"`
	FieldsChanged         bool `json:"fields_changed"`
	CommentsClosedChanged bool `json:"comments_closed_changed"`
}

// jsonEqual reports whether a and b hold the same JSON value, whatever their
// spacing or key order.
func jsonEqual(a, b json.RawMessage) bool {
	av, aerr := decodeJSON(a)
	bv, berr := decodeJSON(b)
	if aerr != nil || berr != nil {
		return bytes.Equal(a, b)
	}
	return reflect.DeepEqual(av, bv)
}

// decodeJSON reads numbers as exact rationals, so two integers past float64's
// precision differ while 1 and 1.0 stay equal.
func decodeJSON(raw json.RawMessage) (any, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		return nil, err
	}
	return exactNumbers(v)
}

// exactNumber is a JSON number in lowest terms, typed so it never equals a string.
type exactNumber string

func exactNumbers(v any) (any, error) {
	switch t := v.(type) {
	case json.Number:
		r, ok := new(big.Rat).SetString(t.String())
		if !ok {
			return nil, fmt.Errorf("number %q", t)
		}
		return exactNumber(r.RatString()), nil
	case map[string]any:
		for k, e := range t {
			n, err := exactNumbers(e)
			if err != nil {
				return nil, err
			}
			t[k] = n
		}
	case []any:
		for i, e := range t {
			n, err := exactNumbers(e)
			if err != nil {
				return nil, err
			}
			t[i] = n
		}
	}
	return v, nil
}

// Compare returns the pinned and latest text of entryID in the release. u must
// be able to read the entry, or it is content.ErrForbidden.
func (s *Store) Compare(ctx context.Context, releaseID, entryID uuid.UUID, u *auth.User) (Comparison, error) {
	var c Comparison
	var authorID *uuid.UUID
	var pinnedFields json.RawMessage
	var pinnedType string
	err := s.pool.QueryRow(ctx, `SELECT e.author_id, re.title, re.excerpt, re.body, re.fields, re.type, re.comments_closed,
			e.comments_closed, (e.version <> re.pinned_version OR e.terms_version <> re.pinned_terms_version)
		FROM release_entries re JOIN entries e ON e.id = re.entry_id
		WHERE re.release_id = $1 AND re.entry_id = $2`, releaseID, entryID).
		Scan(&authorID, &c.Pinned.Title, &c.Pinned.Excerpt, &c.Pinned.Body, &pinnedFields, &pinnedType, &c.Pinned.CommentsClosed, &c.LiveCommentsClosed, &c.ChangedSincePin)
	if errors.Is(err, pgx.ErrNoRows) {
		// Access comes first, so a 403 or 404 does not say whether the entry
		// is in the release.
		return Comparison{}, s.notInRelease(ctx, entryID, u)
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
	c.Latest = Version{Title: latest.Title, Excerpt: latest.Excerpt, Body: latest.Body, Fields: latest.Fields, CommentsClosed: latest.CommentsClosed}
	// The pin is shown as the type it publishes, which the entry may have left.
	pinned := latest
	pinned.Type = pinnedType
	pinned, err = s.content.WithStoredFields(pinned, pinnedType, pinnedFields)
	if err != nil {
		return Comparison{}, err
	}
	c.Pinned.Fields = pinned.Fields
	c.TitleChanged = c.Pinned.Title != c.Latest.Title
	c.ExcerptChanged = c.Pinned.Excerpt != c.Latest.Excerpt
	c.BodyChanged = !jsonEqual(c.Pinned.Body, c.Latest.Body)
	c.FieldsChanged = !jsonEqual(c.Pinned.Fields, c.Latest.Fields)
	c.CommentsClosedChanged = c.Pinned.CommentsClosed != c.Latest.CommentsClosed
	return c, nil
}

// notInRelease is the error for an entry that is not in the release: forbidden
// when u may not read the entry, so that the answer is the same whether or not
// it is a member.
func (s *Store) notInRelease(ctx context.Context, entryID uuid.UUID, u *auth.User) error {
	var authorID *uuid.UUID
	err := s.pool.QueryRow(ctx, `SELECT author_id FROM entries WHERE id = $1`, entryID).Scan(&authorID)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if !auth.CanAccessEntry(u, authorID) {
		return content.ErrForbidden
	}
	return ErrNotFound
}

// Use chooses which version of an entry the release publishes. "latest"
// re-pins the entry to its latest version. "pinned" keeps the pinned content
// and accepts the entry's changes since: the release then publishes the pin,
// and the newer working draft stays as the entry's working draft. u must be
// able to edit the entry, and to publish it when the release is scheduled.
func (s *Store) Use(ctx context.Context, releaseID, entryID uuid.UUID, use string, u *auth.User) (Release, error) {
	if use != "latest" && use != "pinned" {
		return Release{}, ValidationError{Msg: `use must be "latest" or "pinned"`, Field: "use"}
	}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := auth.LockSchedulingTx(ctx, tx, u); err != nil {
			return err
		}
		var status string
		err := tx.QueryRow(ctx, `SELECT status FROM releases WHERE id = $1 FOR NO KEY UPDATE`, releaseID).Scan(&status)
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
		if u == nil || !auth.CanEditEntry(u, entry.AuthorID, entry.Status) || !mayChangeMember(u, status, entry.AuthorID) {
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
				type = $6, lang = $7, title = $8, slug = $9, body = $10, seo = $11, cover_media_id = $12, excerpt = $13, comments_closed = $15, fields = $14
				WHERE release_id = $1 AND entry_id = $2`,
				releaseID, entryID, kind, entry.Version, termsVersion, entry.Type, entry.Lang, entry.Title, entry.Slug, entry.Body, entry.SEO, entry.CoverMediaID, entry.Excerpt, entry.StoredFields(), entry.CommentsClosed)
		}
		if err != nil {
			return err
		}
		if status == "scheduled" {
			if err := content.ReserveAddressesTx(ctx, tx, entryID); err != nil {
				return err
			}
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
		if !auth.CanPreviewEntry(u, authorID, status) {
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
// release is published: the pinned content over the entry. Only entries that
// creator, the user whose link this is, may still preview as they are now are
// returned, so an entry added to the release later and out of their reach stays
// out. It returns none when creator is nil.
func (s *Store) PreviewEntries(ctx context.Context, releaseID uuid.UUID, creator *auth.User) ([]content.Entry, error) {
	if creator == nil {
		return nil, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT re.entry_id, re.type, re.lang, re.title, re.slug, re.body, re.seo, re.cover_media_id, re.excerpt, re.comments_closed, re.fields
		FROM release_entries re WHERE re.release_id = $1 ORDER BY re.added_at, re.entry_id`, releaseID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type pin struct {
		id             uuid.UUID
		typ            string
		lang           string
		title          string
		slug           string
		body, seo      json.RawMessage
		cover          *uuid.UUID
		excerpt        string
		commentsClosed bool
		fields         json.RawMessage
	}
	var pins []pin
	for rows.Next() {
		var p pin
		if err := rows.Scan(&p.id, &p.typ, &p.lang, &p.title, &p.slug, &p.body, &p.seo, &p.cover, &p.excerpt, &p.commentsClosed, &p.fields); err != nil {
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
		if !auth.PreviewLinkOpens(creator, e.AuthorID, e.Status) {
			continue
		}
		e.Type, e.Lang, e.Title, e.Slug, e.Body, e.SEO, e.CoverMediaID, e.Excerpt, e.CommentsClosed = p.typ, p.lang, p.title, p.slug, p.body, p.seo, p.cover, p.excerpt, p.commentsClosed
		if e, err = s.content.WithStoredFields(e, p.typ, p.fields); err != nil {
			return nil, err
		}
		entries = append(entries, e)
	}
	return entries, nil
}

// PreviewLinkOpens returns whether a link to the release shows anything when
// creator made it: at least one entry PreviewEntries would return.
func (s *Store) PreviewLinkOpens(ctx context.Context, releaseID uuid.UUID) (func(creator *auth.User) bool, error) {
	type member struct {
		AuthorID *uuid.UUID
		Status   string
	}
	rows, err := s.pool.Query(ctx, `SELECT e.author_id, e.status FROM release_entries re
		JOIN entries e ON e.id = re.entry_id WHERE re.release_id = $1`, releaseID)
	if err != nil {
		return nil, err
	}
	members, err := pgx.CollectRows(rows, pgx.RowToStructByPos[member])
	if err != nil {
		return nil, err
	}
	return func(creator *auth.User) bool {
		return slices.ContainsFunc(members, func(m member) bool { return auth.PreviewLinkOpens(creator, m.AuthorID, m.Status) })
	}, nil
}

// CanManageLinks reports whether u may see and turn off every preview link of
// the release: its owner, or a user who may edit any entry. It is ErrNotFound for
// an unknown release.
func (s *Store) CanManageLinks(ctx context.Context, releaseID uuid.UUID, u *auth.User) (bool, error) {
	var ownerID *uuid.UUID
	err := s.pool.QueryRow(ctx, `SELECT owner_id FROM releases WHERE id = $1`, releaseID).Scan(&ownerID)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, ErrNotFound
	}
	if err != nil {
		return false, err
	}
	return canManageRelease(u, ownerID), nil
}
