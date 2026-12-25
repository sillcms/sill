// Package globals stores site-wide fields, such as the phone number or the
// footer text, with one value per language. Themes show them, and text blocks
// insert them by key, so an edit here changes every page that uses one.
package globals

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/db"
	"gocms/api/internal/deploy"
	"gocms/api/internal/redirects"
)

var (
	ErrNotFound = db.NotFound("not found")
	ErrConflict = db.Conflict("a global with this key already exists")
)

// ValidationError is safe to show to API callers. Field names the input field
// the message belongs to, or is empty when no single field is known.
type ValidationError struct {
	Msg   string
	Field string
}

func (e ValidationError) Error() string { return e.Msg }

// ValidationField names the input field the message belongs to.
func (e ValidationError) ValidationField() string { return e.Field }

const (
	TypeText     = "text"
	TypeLongText = "long_text"
	TypeLink     = "link"
	TypeImage    = "image"
	TypeLinks    = "links"
)

const (
	maxText     = 500
	maxLongText = 5000
	maxLinks    = 50
	maxHref     = 2048
)

var keyPattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)

// Global is one field and its value in each language that has one.
type Global struct {
	ID        uuid.UUID                  `json:"id"`
	Key       string                     `json:"key"`
	Label     string                     `json:"label"`
	Type      string                     `json:"type"`
	Public    bool                       `json:"public"`
	Values    map[string]json.RawMessage `json:"values"`
	CreatedAt time.Time                  `json:"created_at"`
	UpdatedAt time.Time                  `json:"updated_at"`
}

// Input creates or replaces a global. Key is fixed once created, because
// themes and text blocks refer to it; Update ignores it. A language whose
// value is null or empty has no value and falls back to the default language.
type Input struct {
	Key    string                     `json:"key"`
	Label  string                     `json:"label"`
	Type   string                     `json:"type"`
	Public *bool                      `json:"public"`
	Values map[string]json.RawMessage `json:"values"`
}

// Link is the value of a link field and each item of a links field.
type Link struct {
	Label string `json:"label"`
	Href  string `json:"href"`
}

// Image is the value of an image field.
type Image struct {
	Src string `json:"src"`
	Alt string `json:"alt"`
}

// Use is an entry whose body, or working draft, inserts a global.
type Use struct {
	ID     uuid.UUID `json:"id"`
	Type   string    `json:"type"`
	Lang   string    `json:"lang"`
	Title  string    `json:"title"`
	Status string    `json:"status"`
}

type Store struct {
	pool   *pgxpool.Pool
	notify deploy.PublicChangeNotifier
}

func NewStore(pool *pgxpool.Pool, notify deploy.PublicChangeNotifier) *Store {
	return &Store{pool: pool, notify: deploy.RequireNotifier(notify)}
}

const cols = `id, key, label, type, public, "values", created_at, updated_at`

func scan(row pgx.Row) (Global, error) {
	var g Global
	err := row.Scan(&g.ID, &g.Key, &g.Label, &g.Type, &g.Public, &g.Values, &g.CreatedAt, &g.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Global{}, ErrNotFound
	}
	if g.Values == nil {
		g.Values = map[string]json.RawMessage{}
	}
	return g, err
}

// List returns the globals whose key sorts after the given one, in key order;
// an empty after starts at the first. Keys never change, so a caller that
// passes the last key it got misses no row when others are deleted or
// relabeled between its calls. Hidden rows are included only when
// includeHidden is true, so limit and offset count the rows the caller may
// receive.
func (s *Store) List(ctx context.Context, after string, limit, offset int, includeHidden bool) ([]Global, error) {
	if after != "" && !keyPattern.MatchString(after) {
		return nil, ValidationError{Msg: "after must be a global's key", Field: "after"}
	}
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.pool.Query(ctx, `SELECT `+cols+` FROM globals WHERE ($3::boolean OR public) AND key > $4 ORDER BY key LIMIT $1 OFFSET $2`,
		min(limit, 100), max(offset, 0), includeHidden, after)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Global{}
	for rows.Next() {
		g, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

func (s *Store) Get(ctx context.Context, id uuid.UUID) (Global, error) {
	return scan(s.pool.QueryRow(ctx, `SELECT `+cols+` FROM globals WHERE id = $1`, id))
}

func (s *Store) Create(ctx context.Context, in Input) (Global, error) {
	if !keyPattern.MatchString(in.Key) {
		return Global{}, ValidationError{Msg: "key must start with a letter and use only a-z, 0-9 and _ (at most 63 characters)", Field: "key"}
	}
	return s.write(ctx, "Created", func(tx pgx.Tx) (Global, error) {
		values, err := cleanValues(ctx, tx, in, nil)
		if err != nil {
			return Global{}, err
		}
		public := in.Public == nil || *in.Public
		return scan(tx.QueryRow(ctx, `INSERT INTO globals (key, label, type, public, "values")
			VALUES ($1, $2, $3, $4, $5) RETURNING `+cols, in.Key, strings.TrimSpace(in.Label), in.Type, public, values))
	})
}

func (s *Store) Update(ctx context.Context, id uuid.UUID, in Input) (Global, error) {
	return s.write(ctx, "Changed", func(tx pgx.Tx) (Global, error) {
		stored, err := scan(tx.QueryRow(ctx, `SELECT `+cols+` FROM globals WHERE id = $1 FOR UPDATE`, id))
		if err != nil {
			return Global{}, err
		}
		values, err := cleanValues(ctx, tx, in, storedHrefs(stored))
		if err != nil {
			return Global{}, err
		}
		return scan(tx.QueryRow(ctx, `UPDATE globals
			SET label = $2, type = $3, public = coalesce($4, public), "values" = $5, updated_at = now()
			WHERE id = $1 RETURNING `+cols, id, strings.TrimSpace(in.Label), in.Type, in.Public, values))
	})
}

// Delete removes a global. Text blocks that insert it keep the reference and
// render nothing in its place.
func (s *Store) Delete(ctx context.Context, id uuid.UUID) error {
	_, err := s.write(ctx, "Deleted", func(tx pgx.Tx) (Global, error) {
		return scan(tx.QueryRow(ctx, `DELETE FROM globals WHERE id = $1 RETURNING `+cols, id))
	})
	return err
}

// Usage lists the entries that insert the global with this key in their body
// or their working draft, so the admin can warn before a delete. An insertion
// is an inline object in a block's children; a global left in markDefs never
// resolves on the site, so it is not one.
func (s *Store) Usage(ctx context.Context, key string) ([]Use, error) {
	rows, err := s.pool.Query(ctx, `SELECT e.id, e.type, e.lang, e.title, e.status
		FROM entries e
		LEFT JOIN entry_drafts d ON d.entry_id = e.id
		WHERE e.status <> 'trash'
		  AND (jsonb_path_exists(e.body, '$.**.children[*] ? (@._type == "global" && @.key == $k)', jsonb_build_object('k', $1::text))
		    OR jsonb_path_exists(d.body, '$.**.children[*] ? (@._type == "global" && @.key == $k)', jsonb_build_object('k', $1::text)))
		ORDER BY e.title, e.lang
		LIMIT 100`, key)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Use, error) {
		var u Use
		err := row.Scan(&u.ID, &u.Type, &u.Lang, &u.Title, &u.Status)
		return u, err
	})
}

// Public returns the value of each public global in lang, or in the default
// language when lang has none. A global with no value in either is left out.
// found is false when lang is not an active language. The language check is
// part of the same query, so a render costs one round trip.
func (s *Store) Public(ctx context.Context, lang string) (values map[string]json.RawMessage, found bool, err error) {
	rows, err := s.pool.Query(ctx, `SELECT g.key, coalesce(g."values" -> l.code, g."values" -> d.code)
		FROM languages l
		LEFT JOIN languages d ON d.is_default
		LEFT JOIN globals g ON g.public
		WHERE l.code = $1 AND l.active`, lang)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	out := map[string]json.RawMessage{}
	for rows.Next() {
		found = true
		var key *string
		var value json.RawMessage
		if err := rows.Scan(&key, &value); err != nil {
			return nil, false, err
		}
		if key != nil && value != nil {
			out[*key] = value
		}
	}
	return out, found, rows.Err()
}

// write runs a change and its deploy notification in one transaction. Every
// rendered page carries the "site" tag and the themes show globals in their
// footers, so a change purges "site", as a menu change does.
func (s *Store) write(ctx context.Context, verb string, fn func(pgx.Tx) (Global, error)) (Global, error) {
	return db.InTx(ctx, s.pool, func(tx pgx.Tx) (Global, error) {
		g, err := fn(tx)
		if err != nil {
			return Global{}, mapErr(err)
		}
		change := deploy.ChangeFor(ctx, fmt.Sprintf("%s global '%s'", verb, g.Label))
		if err := s.notify.PublicContentChangedTx(ctx, tx, []string{"site"}, change); err != nil {
			return Global{}, fmt.Errorf("queue publish: %w", err)
		}
		return g, nil
	})
}

// storedHrefs returns the link addresses g holds. A save may send them again
// whatever their length: one over maxHref can be in a language the Globals
// screen does not show, where nobody could shorten it. A value that does not
// decode holds no address, so its error is dropped.
func storedHrefs(g Global) map[string]bool {
	hrefs := map[string]bool{}
	for _, raw := range g.Values {
		var links []Link
		switch g.Type {
		case TypeLink:
			links = make([]Link, 1)
			_ = json.Unmarshal(raw, &links[0])
		case TypeLinks:
			_ = json.Unmarshal(raw, &links)
		}
		for _, link := range links {
			hrefs[link.Href] = true
		}
	}
	return hrefs
}

// cleanValues validates in's label, type and values, and returns the values
// to store: one per known language, with empty values left out. Only an
// address in stored may be longer than maxHref.
func cleanValues(ctx context.Context, tx pgx.Tx, in Input, stored map[string]bool) (map[string]json.RawMessage, error) {
	label := strings.TrimSpace(in.Label)
	if label == "" || utf8.RuneCountInString(label) > 100 {
		return nil, ValidationError{Msg: "label must be 1 to 100 characters", Field: "label"}
	}
	switch in.Type {
	case TypeText, TypeLongText, TypeLink, TypeImage, TypeLinks:
	default:
		return nil, ValidationError{Msg: "type must be text, long_text, link, image or links", Field: "type"}
	}
	known := map[string]bool{}
	rows, err := tx.Query(ctx, `SELECT code FROM languages`)
	if err != nil {
		return nil, err
	}
	codes, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	for _, code := range codes {
		known[code] = true
	}
	out := map[string]json.RawMessage{}
	for lang, raw := range in.Values {
		if !known[lang] {
			return nil, ValidationError{Msg: fmt.Sprintf("unknown language %q", lang), Field: "values"}
		}
		value, err := cleanValue(in.Type, raw, stored)
		if err != nil {
			return nil, ValidationError{Msg: fmt.Sprintf("%s value: %s", lang, err.Error()), Field: "values." + lang}
		}
		if value != nil {
			out[lang] = value
		}
	}
	return out, nil
}

// cleanValue checks one value against the field type and returns it
// re-encoded, or nil when the value is empty.
func cleanValue(typ string, raw json.RawMessage, stored map[string]bool) (json.RawMessage, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	switch typ {
	case TypeText, TypeLongText:
		var text string
		if err := json.Unmarshal(raw, &text); err != nil {
			return nil, errors.New("must be a string")
		}
		limit := maxText
		if typ == TypeLongText {
			limit = maxLongText
		}
		if utf8.RuneCountInString(text) > limit {
			return nil, fmt.Errorf("must be at most %d characters", limit)
		}
		if strings.TrimSpace(text) == "" {
			return nil, nil
		}
		return json.Marshal(text)
	case TypeLink:
		var link Link
		if err := decodeStrict(raw, &link); err != nil {
			return nil, errors.New("must be an object with label and href")
		}
		if link.Href == "" && link.Label == "" {
			return nil, nil
		}
		if err := checkLink(link, stored); err != nil {
			return nil, err
		}
		return json.Marshal(link)
	case TypeImage:
		var img Image
		if err := decodeStrict(raw, &img); err != nil {
			return nil, errors.New("must be an object with src and alt")
		}
		if img.Src == "" {
			return nil, nil
		}
		if !validMediaSrc(img.Src) {
			return nil, errors.New("image src must be a /media/ path")
		}
		return json.Marshal(img)
	case TypeLinks:
		var links []Link
		if err := decodeStrict(raw, &links); err != nil {
			return nil, errors.New("must be a list of objects with label and href")
		}
		if len(links) == 0 {
			return nil, nil
		}
		if len(links) > maxLinks {
			return nil, fmt.Errorf("must have at most %d links", maxLinks)
		}
		for _, link := range links {
			if err := checkLink(link, stored); err != nil {
				return nil, err
			}
		}
		return json.Marshal(links)
	}
	return nil, errors.New("unknown type")
}

func decodeStrict(raw json.RawMessage, v any) error {
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}

func checkLink(link Link, stored map[string]bool) error {
	if strings.TrimSpace(link.Label) == "" || utf8.RuneCountInString(link.Label) > maxText {
		return fmt.Errorf("link label must be 1 to %d characters", maxText)
	}
	if !validHref(link.Href) {
		return errors.New("link href must be a site path, an http(s) URL, or a mailto: or tel: address")
	}
	if utf8.RuneCountInString(link.Href) > maxHref && !stored[link.Href] {
		return fmt.Errorf("link href must be at most %d characters", maxHref)
	}
	return nil
}

// validHref accepts what the public renderer links to: a site path, an
// absolute http(s) URL, or a mailto: or tel: address.
func validHref(href string) bool {
	if redirects.ValidTarget(href) {
		return true
	}
	lower := strings.ToLower(href)
	if !strings.HasPrefix(lower, "mailto:") && !strings.HasPrefix(lower, "tel:") {
		return false
	}
	return len(href) > len("tel:") && !strings.ContainsFunc(href, func(r rune) bool { return r <= ' ' || r == 0x7f || r == '\\' })
}

func validMediaSrc(src string) bool {
	if !strings.HasPrefix(src, "/media/") || strings.ContainsAny(src, "?#%\\") {
		return false
	}
	for _, seg := range strings.Split(src, "/") {
		if seg == ".." || seg == "." {
			return false
		}
	}
	return true
}

func mapErr(err error) error {
	switch {
	case db.IsUniqueViolation(err):
		return ErrConflict
	case db.IsCheckViolation(err):
		return ValidationError{Msg: "invalid global"}
	}
	return err
}
