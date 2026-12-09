// Package redirects stores managed redirects and logs paths that were not found.
package redirects

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	pathpkg "path"
	"strings"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/db"
	"gocms/api/internal/deploy"
)

var (
	ErrNotFound = db.NotFound("not found")
	ErrConflict = db.Conflict("a redirect with this source path already exists")
)

// ValidationError is safe to show to API callers. Field names the input field
// the message belongs to, or is empty when no single field is known.
type ValidationError struct {
	Msg   string
	Field string
}

func (e ValidationError) Error() string { return e.Msg }

// ValidationField names the input field the message belongs to, or "" when no
// single field is known. It marks the error as safe to show to API callers.
func (e ValidationError) ValidationField() string { return e.Field }

type Redirect struct {
	ID         uuid.UUID `json:"id"`
	SourcePath string    `json:"source_path"`
	Target     string    `json:"target"`
	Status     int       `json:"status"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

type Input struct {
	SourcePath string `json:"source_path"`
	Target     string `json:"target"`
	Status     int    `json:"status"`
}

// IsPatternSource reports whether source is a pattern matching every path under
// the prefix before its final asterisk.
func IsPatternSource(source string) bool {
	return strings.HasSuffix(source, "/*")
}

type NotFound struct {
	Path      string     `json:"path"`
	Hits      int64      `json:"hits"`
	Hits30d   int64      `json:"hits_30d"`
	FirstSeen time.Time  `json:"first_seen"`
	LastSeen  time.Time  `json:"last_seen"`
	Referrer  string     `json:"referrer"`
	Bot       bool       `json:"bot"`
	IgnoredAt *time.Time `json:"ignored_at"`
	SeenAt    *time.Time `json:"seen_at"`
}

// NotFoundHit is one visitor request that ended in a 404.
type NotFoundHit struct {
	Path string
	// Referrer is the raw Referer header; RecordNotFound keeps only its
	// http(s) origin and path.
	Referrer string
	Bot      bool
}

// EntryRef is the part of an entry that determines its public URL.
type EntryRef struct {
	Type string
	Slug string
	Lang string
}

// Language is the part of a language that determines its public URL prefix.
type Language struct {
	Code      string
	URLPrefix string
	IsDefault bool
}

// EntryPath is the Go equivalent of web/src/lib/cms.ts entryPath.
func EntryPath(e EntryRef, langs []Language) string {
	prefix := ""
	for _, lang := range langs {
		if lang.Code == e.Lang {
			if !lang.IsDefault && lang.URLPrefix != "" {
				prefix = lang.URLPrefix + "/"
			}
			break
		}
	}
	if e.Type == "page" && e.Slug == "home" {
		return "/" + prefix
	}
	if e.Type == "post" {
		return "/" + prefix + "blog/" + e.Slug + "/"
	}
	return "/" + prefix + e.Slug + "/"
}

type Store struct {
	pool           *pgxpool.Pool
	notify         deploy.PublicChangeNotifier
	notFoundWrites atomic.Uint64
}

func NewStore(pool *pgxpool.Pool, notify deploy.PublicChangeNotifier) *Store {
	return &Store{pool: pool, notify: deploy.RequireNotifier(notify)}
}

const cols = `id, source_path, target, status, created_at, updated_at`

func scan(row pgx.Row) (Redirect, error) {
	var r Redirect
	err := row.Scan(&r.ID, &r.SourcePath, &r.Target, &r.Status, &r.CreatedAt, &r.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return r, ErrNotFound
	}
	return r, err
}

func collect(rows pgx.Rows, err error) ([]Redirect, error) {
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Redirect, error) { return scan(row) })
}

func (s *Store) List(ctx context.Context) ([]Redirect, error) {
	return collect(s.pool.Query(ctx, `SELECT `+cols+` FROM redirects ORDER BY source_path`))
}

// ListPage returns one page of redirects for the admin list.
func (s *Store) ListPage(ctx context.Context, limit, offset int) ([]Redirect, error) {
	return collect(s.pool.Query(ctx, `SELECT `+cols+` FROM redirects ORDER BY source_path
		LIMIT $1 OFFSET $2`, limit, offset))
}

func (s *Store) Get(ctx context.Context, id uuid.UUID) (Redirect, error) {
	return scan(s.pool.QueryRow(ctx, `SELECT `+cols+` FROM redirects WHERE id = $1`, id))
}

// patternMatchesPath is the SQL condition under which a pattern row's
// source_path matches the site path in $1.
const patternMatchesPath = `source_path LIKE '%/*' AND left($1, length(source_path)-1) = left(source_path, length(source_path)-1)`

// GetBySourcePath returns the managed redirect for one site path, expanding
// the longest matching pattern when no exact redirect exists.
func (s *Store) GetBySourcePath(ctx context.Context, path string) (Redirect, error) {
	r, err := scan(s.pool.QueryRow(ctx, `SELECT `+cols+` FROM redirects
		WHERE source_path = $1 OR (`+patternMatchesPath+`)
		ORDER BY (source_path = $1) DESC, length(source_path) DESC LIMIT 1`, path))
	if err != nil {
		return Redirect{}, err
	}
	if IsPatternSource(r.SourcePath) {
		prefix := strings.TrimSuffix(r.SourcePath, "*")
		target, valid := ExpandPatternTarget(r.Target, strings.TrimPrefix(path, prefix))
		if !valid {
			return Redirect{}, ErrNotFound
		}
		r.Target = target
	}
	return r, nil
}

func (s *Store) Create(ctx context.Context, in Input) (Redirect, error) {
	if err := in.validate(); err != nil {
		return Redirect{}, err
	}
	return s.write(ctx, func(tx pgx.Tx) (Redirect, error) {
		return scan(tx.QueryRow(ctx, `INSERT INTO redirects (id, source_path, target, status)
			VALUES ($1, $2, $3, $4) RETURNING `+cols, uuid.New(), in.SourcePath, in.Target, in.Status))
	})
}

func (s *Store) Update(ctx context.Context, id uuid.UUID, in Input) (Redirect, error) {
	if err := in.validate(); err != nil {
		return Redirect{}, err
	}
	return s.write(ctx, func(tx pgx.Tx) (Redirect, error) {
		return scan(tx.QueryRow(ctx, `UPDATE redirects SET source_path = $2, target = $3, status = $4,
			entry_id = NULL, term_id = NULL, updated_at = now() WHERE id = $1 RETURNING `+cols, id, in.SourcePath, in.Target, in.Status))
	})
}

func (s *Store) Delete(ctx context.Context, id uuid.UUID) error {
	_, err := s.write(ctx, func(tx pgx.Tx) (Redirect, error) {
		return scan(tx.QueryRow(ctx, `DELETE FROM redirects WHERE id = $1 RETURNING `+cols, id))
	})
	return err
}

// Querier runs a query; pgx.Tx and *pgxpool.Pool both satisfy it.
type Querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// ActiveLanguages returns the languages that shape public URLs.
func ActiveLanguages(ctx context.Context, q Querier) ([]Language, error) {
	rows, err := q.Query(ctx, `SELECT code, url_prefix, is_default FROM languages WHERE active`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	langs := []Language{}
	for rows.Next() {
		var lang Language
		if err := rows.Scan(&lang.Code, &lang.URLPrefix, &lang.IsDefault); err != nil {
			return nil, err
		}
		langs = append(langs, lang)
	}
	return langs, rows.Err()
}

// EntryPathReserved reports whether the entry's path is one the site renders
// itself (a language home or blog index), so the entry can never be served there.
func EntryPathReserved(e EntryRef, langs []Language) bool {
	if e.Type == "page" && e.Slug == "home" {
		return false
	}
	path := EntryPath(e, langs)
	for _, lang := range langs {
		home := EntryPath(EntryRef{Type: "page", Slug: "home", Lang: lang.Code}, langs)
		if path == home || path == home+"blog/" {
			return true
		}
	}
	return false
}

// RecordEntryMoveTx records a permanent redirect when a published entry moves.
// It only changes redirects earlier moves of the same entry created, unless
// manageRedirects is set; a redirect anyone else owns at the new path fails the
// move with a ValidationError.
func RecordEntryMoveTx(ctx context.Context, tx pgx.Tx, entryID uuid.UUID, before, after EntryRef, manageRedirects bool) error {
	if before == after {
		return nil
	}
	langs, err := ActiveLanguages(ctx, tx)
	if err != nil {
		return err
	}

	from := EntryPath(before, langs)
	to := EntryPath(after, langs)
	if from == to {
		return nil
	}
	var owner *uuid.UUID
	err = tx.QueryRow(ctx, `SELECT entry_id FROM redirects WHERE source_path = $1 FOR UPDATE`, to).Scan(&owner)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
	case err != nil:
		return err
	case !manageRedirects && (owner == nil || *owner != entryID):
		return ValidationError{Msg: "a managed redirect uses this address; ask an editor to remove it first", Field: "slug"}
	default:
		// The page now lives at `to`: a redirect away from it would loop (a -> b, then b -> a).
		if _, err := tx.Exec(ctx, `DELETE FROM redirects WHERE source_path = $1`, to); err != nil {
			return err
		}
	}
	// Collapse chains: anything that pointed at the old path now points at the new one.
	if _, err := tx.Exec(ctx, `UPDATE redirects SET target = $2, updated_at = now()
		WHERE target = $1 AND ($4 OR entry_id = $3)`, from, to, entryID, manageRedirects); err != nil {
		return err
	}
	if EntryPathReserved(before, langs) {
		return nil
	}
	// A row owned by anything else at the old path shadowed the entry, so the
	// entry never served that path and the row is left alone.
	_, err = tx.Exec(ctx, `INSERT INTO redirects (id, source_path, target, status, entry_id)
		VALUES ($1, $2, $3, 301, $4)
		ON CONFLICT (source_path) DO UPDATE SET target = EXCLUDED.target, status = EXCLUDED.status, updated_at = now()
		WHERE redirects.entry_id = EXCLUDED.entry_id`,
		uuid.New(), from, to, entryID)
	return err
}

const (
	notFoundLogCap     = 5000
	notFoundPruneEvery = 100
)

// RecordNotFound counts one hit on a missing path. Scanner probes are
// validated but not stored, and return a NotFound with zero hits.
func (s *Store) RecordNotFound(ctx context.Context, hit NotFoundHit) (NotFound, error) {
	path := hit.Path
	if err := ValidateNotFoundPath(path); err != nil {
		return NotFound{}, err
	}
	if !ShouldRecordNotFound(path) {
		return NotFound{Path: path}, nil
	}
	var nf NotFound
	err := s.pool.QueryRow(ctx, `WITH logged AS (
			INSERT INTO not_found_log (path, hits, referrer, bot)
			VALUES ($1, 1, $2, $3)
			ON CONFLICT (path) DO UPDATE SET hits = not_found_log.hits + 1, last_seen = now(),
				referrer = coalesce(EXCLUDED.referrer, not_found_log.referrer),
				bot = not_found_log.bot AND EXCLUDED.bot
			RETURNING path, hits, first_seen, last_seen
		), counted AS (
			INSERT INTO not_found_events (path, day, hits)
			SELECT path, (now() AT TIME ZONE 'UTC')::date, 1 FROM logged
			ON CONFLICT (path, day) DO UPDATE SET hits = not_found_events.hits + 1
		)
		SELECT path, hits, first_seen, last_seen FROM logged`, path, cleanReferrer(hit.Referrer), hit.Bot).
		Scan(&nf.Path, &nf.Hits, &nf.FirstSeen, &nf.LastSeen)
	if err != nil {
		return NotFound{}, err
	}
	if s.notFoundWrites.Add(1)%notFoundPruneEvery == 0 {
		// The hit is already saved; a failed prune is retried on a later write.
		if err := s.pruneNotFoundLog(ctx); err != nil {
			slog.Warn("prune not-found log", "err", err)
		}
	}
	return nf, nil
}

// pruneNotFoundLog keeps the best rows: most hits, then most recently seen,
// and drops daily counts older than the recent window. It runs on a visitor's
// 404, so both deletes share one statement and one round trip.
func (s *Store) pruneNotFoundLog(ctx context.Context) error {
	_, err := s.pool.Exec(ctx, `WITH old_events AS (
		DELETE FROM not_found_events WHERE day < (now() AT TIME ZONE 'UTC')::date - $2::int
	), ranked AS (
		SELECT path, row_number() OVER (ORDER BY hits DESC, last_seen DESC, path) AS keep_rank
		FROM not_found_log
	)
	DELETE FROM not_found_log USING ranked
	WHERE not_found_log.path = ranked.path AND ranked.keep_rank > $1`, notFoundLogCap, notFoundRecentDays)
	return err
}

// write runs a redirect change and its deploy notification in one transaction.
func (s *Store) write(ctx context.Context, fn func(pgx.Tx) (Redirect, error)) (Redirect, error) {
	return db.InTx(ctx, s.pool, func(tx pgx.Tx) (Redirect, error) {
		r, err := fn(tx)
		if err != nil {
			return Redirect{}, mapErr(err)
		}
		if err := s.notify.PublicContentChangedTx(ctx, tx, []string{"redirects"}); err != nil {
			return Redirect{}, fmt.Errorf("queue publish: %w", err)
		}
		return r, nil
	})
}

var validStatus = map[int]bool{301: true, 302: true, 307: true, 410: true, 451: true}

func (in Input) validate() error {
	if !validSitePath(in.SourcePath) {
		return ValidationError{Msg: "source_path must be a site path starting with /", Field: "source_path"}
	}
	if !validSourceSyntax(in.SourcePath) {
		return ValidationError{Msg: "source_path must be a site path, optionally ending in /*", Field: "source_path"}
	}
	if !validInputTarget(in.SourcePath, in.Target) {
		return ValidationError{Msg: "target must be a site path or an absolute http(s) URL", Field: "target"}
	}
	if !validStatus[in.Status] {
		return ValidationError{Msg: "status must be one of 301, 302, 307, 410 or 451", Field: "status"}
	}
	if sendsLocation(in.Status) && targetMatchedBySource(in.SourcePath, in.Target) {
		return ValidationError{Msg: "target must not be matched by source_path", Field: "target"}
	}
	return nil
}

func sendsLocation(status int) bool {
	return status == 301 || status == 302 || status == 307
}

func targetMatchedBySource(source, target string) bool {
	targetPath, local := localTargetPath(target)
	if !local {
		return false
	}
	if IsPatternSource(source) {
		return strings.HasPrefix(targetPath, strings.TrimSuffix(source, "*"))
	}
	return targetPath == source
}

// TargetMatchesPath reports whether target is the same site path as path,
// ignoring a query or fragment because the front door matches only the path.
func TargetMatchesPath(target, path string) bool {
	targetPath, local := localTargetPath(target)
	return local && targetPath == path
}

func localTargetPath(target string) (string, bool) {
	if !strings.HasPrefix(target, "/") || strings.HasPrefix(target, "//") {
		return "", false
	}
	if i := strings.IndexAny(target, "?#"); i >= 0 {
		target = target[:i]
	}
	return target, true
}

// ValidTarget reports whether target is a site path or an absolute http(s) URL.
func ValidTarget(target string) bool {
	if validSitePath(target) {
		return true
	}
	if hasSpaceOrControl(target) {
		return false
	}
	u, err := url.Parse(target)
	return err == nil && u.Host != "" && (strings.EqualFold(u.Scheme, "http") || strings.EqualFold(u.Scheme, "https"))
}

func validSitePath(path string) bool {
	return strings.HasPrefix(path, "/") && !strings.HasPrefix(path, "//") && !strings.HasPrefix(path, "/\\") && !hasSpaceOrControl(path)
}

func validSourceSyntax(path string) bool {
	if strings.Contains(path, "/:") || strings.HasSuffix(path, "!") {
		return false
	}
	if !strings.Contains(path, "*") {
		return true
	}
	return strings.Count(path, "*") == 1 && IsPatternSource(path)
}

func validInputTarget(source, target string) bool {
	if !strings.Contains(target, ":splat") {
		return ValidTarget(target)
	}
	if !IsPatternSource(source) || !splatOnlyInPath(target) {
		return false
	}
	return ValidTarget(strings.ReplaceAll(target, ":splat", "splat"))
}

func splatOnlyInPath(target string) bool {
	total := strings.Count(target, ":splat")
	pathStart := 0
	if !strings.HasPrefix(target, "/") {
		schemeEnd := strings.Index(target, "://")
		if schemeEnd < 0 {
			return false
		}
		authority := target[schemeEnd+3:]
		slash := strings.IndexByte(authority, '/')
		if slash < 0 {
			return false
		}
		pathStart = schemeEnd + 3 + slash
	}
	pathEnd := len(target)
	if i := strings.IndexAny(target[pathStart:], "?#"); i >= 0 {
		pathEnd = pathStart + i
	}
	return strings.Count(target[pathStart:pathEnd], ":splat") == total
}

// ExpandPatternTarget carries a pattern match's remaining path into target.
// The expanded target is validated because the request path controls it.
func ExpandPatternTarget(target, splat string) (string, bool) {
	if !strings.Contains(target, ":splat") {
		return target, true
	}
	expanded := strings.ReplaceAll(target, ":splat", splat)
	if !ValidTarget(expanded) {
		return "", false
	}
	return expanded, true
}

func hasSpaceOrControl(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			return true
		}
	}
	return false
}

var notFoundProbeExtensions = map[string]bool{
	".php":  true,
	".env":  true,
	".asp":  true,
	".aspx": true,
	".cgi":  true,
	".sql":  true,
	".bak":  true,
	".git":  true,
}

// ShouldRecordNotFound filters scanner probes that would otherwise drown out
// real missing pages. It is case-insensitive because scanners use both forms.
func ShouldRecordNotFound(path string) bool {
	lower := strings.ToLower(path)
	if strings.Contains(lower, "/.") {
		return false
	}
	for _, prefix := range []string{"/wp-admin", "/wp-content", "/wp-includes"} {
		if lower == prefix || strings.HasPrefix(lower, prefix+"/") {
			return false
		}
	}
	file := lower
	if i := strings.IndexAny(file, "?#"); i >= 0 {
		file = file[:i]
	}
	return !notFoundProbeExtensions[pathpkg.Ext(file)]
}

// ValidateNotFoundPath applies the public hit endpoint's size and character limits.
func ValidateNotFoundPath(path string) error {
	switch {
	case !strings.HasPrefix(path, "/"):
		return ValidationError{Msg: "path must start with /", Field: "path"}
	case utf8.RuneCountInString(path) > 200:
		return ValidationError{Msg: "path must be at most 200 characters", Field: "path"}
	}
	for _, r := range path {
		if unicode.IsControl(r) {
			return ValidationError{Msg: "path must not contain control characters", Field: "path"}
		}
	}
	return nil
}

func mapErr(err error) error {
	switch {
	case db.IsUniqueViolation(err):
		return ErrConflict
	case db.IsCheckViolation(err):
		return ValidationError{Msg: "invalid redirect"}
	}
	return err
}
