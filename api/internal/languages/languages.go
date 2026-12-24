// Package languages manages the site's languages. A language's URL prefix,
// whether it is active and which language is the default decide every public
// URL, so each change is validated against the whole set and purges the site.
package languages

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/db"
	"gocms/api/internal/deploy"
	"gocms/api/internal/redirects"
)

const (
	MaxName = 100
	maxCode = 35
)

var (
	ErrNotFound = db.NotFound("language not found")
	ErrConflict = db.Conflict("a language with this code already exists")

	codeRe   = regexp.MustCompile(`^[a-z]{2,3}(-[A-Za-z0-9]{2,8})*$`)
	prefixRe = regexp.MustCompile(`^[a-z]{2,3}(-[a-z0-9]{2,8})*$`)

	// First path segments with a fixed meaning: the front door's own routes and
	// the namespaces web/src/lib/resolve.ts gives every language. Keep in step
	// with both. redirects.ContentTypePrefix adds the content types' own.
	reservedPrefixes = map[string]bool{
		"api": true, "mcp": true, "oauth": true, "media": true, "healthz": true, "readyz": true,
		"_image": true, "_astro": true, "theme": true, "index": true,
		"search": true, "category": true, "tag": true, "page": true,
	}
)

// ValidationError is safe to show to API callers.
type ValidationError struct {
	Msg   string
	Field string
}

func (e ValidationError) Error() string { return e.Msg }

// ValidationField names the input field the message belongs to, or "" when no
// single field is known. It marks the error as safe to show to API callers.
func (e ValidationError) ValidationField() string { return e.Field }

type Language struct {
	Code      string `json:"code"`
	Name      string `json:"name"`
	URLPrefix string `json:"url_prefix"`
	IsDefault bool   `json:"is_default"`
	Active    bool   `json:"active"`
	Direction string `json:"direction"`
}

// Input creates a language. URLPrefix defaults to the lower-cased code,
// Direction to ltr and Active to true. A new language is never the default;
// make it the default with an Update.
type Input struct {
	Code      string  `json:"code"`
	Name      string  `json:"name"`
	URLPrefix *string `json:"url_prefix"`
	Direction string  `json:"direction"`
	Active    *bool   `json:"active"`
}

// Update changes the fields that are set. IsDefault can only be set to true:
// the previous default then gets its lower-cased code as its URL prefix.
type Update struct {
	Name      *string `json:"name"`
	URLPrefix *string `json:"url_prefix"`
	Direction *string `json:"direction"`
	Active    *bool   `json:"active"`
	IsDefault *bool   `json:"is_default"`
}

type Store struct {
	pool   *pgxpool.Pool
	notify deploy.PublicChangeNotifier
}

func NewStore(pool *pgxpool.Pool, notify deploy.PublicChangeNotifier) *Store {
	return &Store{pool: pool, notify: deploy.RequireNotifier(notify)}
}

const cols = `code, name, url_prefix, is_default, active, direction`

func scan(row pgx.Row) (Language, error) {
	var l Language
	err := row.Scan(&l.Code, &l.Name, &l.URLPrefix, &l.IsDefault, &l.Active, &l.Direction)
	if errors.Is(err, pgx.ErrNoRows) {
		return l, ErrNotFound
	}
	return l, err
}

// List returns every language, inactive ones included, default first.
func (s *Store) List(ctx context.Context, limit, offset int) ([]Language, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+cols+` FROM languages ORDER BY is_default DESC, code LIMIT $1 OFFSET $2`, limit, offset)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Language, error) { return scan(row) })
}

// ListActive returns every active language, default first. It has no limit:
// a site has few languages and callers need all of them.
func (s *Store) ListActive(ctx context.Context) ([]Language, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+cols+` FROM languages WHERE active ORDER BY is_default DESC, code`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Language, error) { return scan(row) })
}

// Create adds a language. It returns ErrConflict when the code exists and a
// ValidationError for an invalid field or a URL prefix another language or a
// default-language page already uses.
func (s *Store) Create(ctx context.Context, in Input) (Language, error) {
	l := Language{Code: strings.TrimSpace(in.Code), Name: in.Name, Direction: in.Direction, Active: true}
	if !codeRe.MatchString(l.Code) || len(l.Code) > maxCode {
		return Language{}, ValidationError{Msg: "code must be a language tag such as de or pt-BR", Field: "code"}
	}
	l.URLPrefix = strings.ToLower(l.Code)
	if in.URLPrefix != nil {
		l.URLPrefix = *in.URLPrefix
	}
	if l.Direction == "" {
		l.Direction = "ltr"
	}
	if in.Active != nil {
		l.Active = *in.Active
	}
	if err := l.normalize(); err != nil {
		return Language{}, err
	}
	return db.InTx(ctx, s.pool, func(tx pgx.Tx) (Language, error) {
		if err := lock(ctx, tx); err != nil {
			return Language{}, err
		}
		before, err := redirects.ActiveLanguages(ctx, tx)
		if err != nil {
			return Language{}, err
		}
		created, err := scan(tx.QueryRow(ctx, `INSERT INTO languages (code, name, url_prefix, is_default, active, direction)
			VALUES ($1, $2, $3, false, $4, $5) RETURNING `+cols, l.Code, l.Name, l.URLPrefix, l.Active, l.Direction))
		if db.IsUniqueViolation(err) {
			return Language{}, ErrConflict
		}
		if err != nil {
			return Language{}, err
		}
		if err := checkPrefixes(ctx, tx, []string{created.Code}, false); err != nil {
			return Language{}, err
		}
		if created.Active {
			if err := recordMove(ctx, tx, before); err != nil {
				return Language{}, err
			}
			change := deploy.ChangeFor(ctx, fmt.Sprintf("Added language '%s'", created.Code))
			if err := s.notify.PublicContentChangedTx(ctx, tx, []string{"site"}, change); err != nil {
				return Language{}, fmt.Errorf("queue publish: %w", err)
			}
		}
		return created, nil
	})
}

// Update changes one language. The default language cannot be deactivated,
// given a URL prefix or unset; another language takes its place by setting
// IsDefault. When a language's URL prefix changes, its old addresses redirect
// to the new ones. It returns ErrNotFound and ValidationError like Create.
func (s *Store) Update(ctx context.Context, code string, in Update) (Language, error) {
	return db.InTx(ctx, s.pool, func(tx pgx.Tx) (Language, error) {
		if err := lock(ctx, tx); err != nil {
			return Language{}, err
		}
		before, err := redirects.ActiveLanguages(ctx, tx)
		if err != nil {
			return Language{}, err
		}
		l, err := scan(tx.QueryRow(ctx, `SELECT `+cols+` FROM languages WHERE code = $1`, code))
		if err != nil {
			return Language{}, err
		}
		if in.Name != nil {
			l.Name = *in.Name
		}
		if in.URLPrefix != nil {
			l.URLPrefix = *in.URLPrefix
		}
		if in.Direction != nil {
			l.Direction = *in.Direction
		}
		if in.Active != nil {
			l.Active = *in.Active
		}
		makeDefault := false
		if in.IsDefault != nil {
			if !*in.IsDefault && l.IsDefault {
				return Language{}, ValidationError{Msg: "make another language the default instead", Field: "is_default"}
			}
			makeDefault = *in.IsDefault && !l.IsDefault
		}
		if makeDefault {
			// Moving the default away later gives this language its code as prefix.
			if !validPrefix(strings.ToLower(l.Code)) {
				return Language{}, ValidationError{Msg: "a language whose code cannot be a URL prefix cannot be the default", Field: "is_default"}
			}
			l.IsDefault = true
		}
		if l.IsDefault {
			if !l.Active {
				return Language{}, ValidationError{Msg: "the default language must be active", Field: "active"}
			}
			if in.URLPrefix != nil && *in.URLPrefix != "" {
				return Language{}, ValidationError{Msg: "the default language has no URL prefix", Field: "url_prefix"}
			}
			l.URLPrefix = ""
		}
		if err := l.normalize(); err != nil {
			return Language{}, err
		}
		touched := []string{l.Code}
		if makeDefault {
			var previous string
			if err := tx.QueryRow(ctx, `UPDATE languages SET is_default = false, url_prefix = lower(code)
				WHERE is_default RETURNING code`).Scan(&previous); err != nil {
				return Language{}, err
			}
			if !validPrefix(strings.ToLower(previous)) {
				return Language{}, ValidationError{Msg: fmt.Sprintf("the current default %s cannot move: its code cannot be a URL prefix", previous), Field: "is_default"}
			}
			touched = append(touched, previous)
		}
		updated, err := scan(tx.QueryRow(ctx, `UPDATE languages SET name = $2, url_prefix = $3, is_default = $4, active = $5, direction = $6
			WHERE code = $1 RETURNING `+cols, l.Code, l.Name, l.URLPrefix, l.IsDefault, l.Active, l.Direction))
		if err != nil {
			return Language{}, err
		}
		if err := checkPrefixes(ctx, tx, touched, makeDefault); err != nil {
			return Language{}, err
		}
		if err := recordMove(ctx, tx, before); err != nil {
			return Language{}, err
		}
		change := deploy.ChangeFor(ctx, fmt.Sprintf("Updated language '%s'", l.Code))
		if err := s.notify.PublicContentChangedTx(ctx, tx, []string{"site"}, change); err != nil {
			return Language{}, fmt.Errorf("queue publish: %w", err)
		}
		return updated, nil
	})
}

// recordMove updates redirects for the change from the active languages
// before to the current ones.
func recordMove(ctx context.Context, tx pgx.Tx, before []redirects.Language) error {
	after, err := redirects.ActiveLanguages(ctx, tx)
	if err != nil {
		return err
	}
	if err := redirects.RecordLanguageMoveTx(ctx, tx, before, after); err != nil {
		return fmt.Errorf("record language redirects: %w", err)
	}
	return nil
}

// normalize validates the fields every language needs. URLPrefix is checked
// only for non-default languages; the default is always served without one.
func (l *Language) normalize() error {
	l.Name = strings.TrimSpace(l.Name)
	if l.Name == "" || utf8.RuneCountInString(l.Name) > MaxName || strings.IndexFunc(l.Name, unicode.IsControl) >= 0 {
		return ValidationError{Msg: fmt.Sprintf("name is required and must be at most %d characters", MaxName), Field: "name"}
	}
	if l.Direction != "ltr" && l.Direction != "rtl" {
		return ValidationError{Msg: "direction must be ltr or rtl", Field: "direction"}
	}
	if l.IsDefault {
		return nil
	}
	if !validPrefix(l.URLPrefix) {
		return ValidationError{Msg: "url_prefix must be a lower-case language tag such as de or pt-br", Field: "url_prefix"}
	}
	return nil
}

func validPrefix(prefix string) bool {
	return prefixRe.MatchString(prefix) && !reservedPrefixes[prefix] && !redirects.ContentTypePrefix(prefix)
}

// lock serializes language writes so the checks below see a stable set. It
// also waits for entry and term writes holding redirects.LockAddressesTx, so
// checkPrefixes and the redirects a move records see their committed result.
func lock(ctx context.Context, tx pgx.Tx) error {
	_, err := tx.Exec(ctx, `LOCK TABLE languages IN SHARE ROW EXCLUSIVE MODE`)
	return err
}

// checkPrefixes rejects a URL prefix of the touched languages that another
// language shares, or that an active language uses while a default-language
// page has the same slug, since both would claim the same address. Trashed
// pages and unpublished draft slugs count too: restoring or publishing them
// does not check prefixes again. When the default moved, every active
// language is checked against the new default's pages.
func checkPrefixes(ctx context.Context, tx pgx.Tx, touched []string, defaultMoved bool) error {
	var shared bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM languages a
		JOIN languages b ON b.url_prefix = a.url_prefix AND b.code <> a.code AND NOT b.is_default
		WHERE NOT a.is_default AND a.code = ANY($1))`, touched).Scan(&shared); err != nil {
		return err
	}
	if shared {
		return ValidationError{Msg: "another language already uses this URL prefix", Field: "url_prefix"}
	}
	var page string
	err := tx.QueryRow(ctx, `SELECT l.url_prefix FROM languages l
		JOIN (SELECT type, slug, lang FROM entries UNION ALL SELECT type, slug, lang FROM entry_drafts) e
			ON e.type = 'page' AND e.slug = l.url_prefix AND e.lang = (SELECT code FROM languages WHERE is_default)
		WHERE l.active AND NOT l.is_default AND ($2 OR l.code = ANY($1))
		LIMIT 1`, touched, defaultMoved).Scan(&page)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return ValidationError{Msg: fmt.Sprintf("a default-language page already uses the address /%s/", page), Field: "url_prefix"}
}
