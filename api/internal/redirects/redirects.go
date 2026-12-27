// Package redirects stores managed redirects and logs paths that were not found.
package redirects

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	pathpkg "path"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/db"
	"gocms/api/internal/deploy"
	"gocms/api/internal/model"
	"gocms/api/internal/model/types"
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
	// MatchKind is MatchExact or MatchPattern; Params lists a pattern's
	// :name parameters in source order, then splat for a final /*.
	MatchKind string   `json:"match_kind"`
	Params    []string `json:"params"`
	// EntryID is set when an entry move created the redirect and no editor
	// has changed it since.
	EntryID *uuid.UUID `json:"entry_id"`
	// OnlyWhenMissing marks a redirect a WordPress import wrote: the front
	// door serves it only where the site would otherwise answer 404. An
	// editor's change clears it.
	OnlyWhenMissing bool       `json:"only_when_missing"`
	CreatedBy       *uuid.UUID `json:"created_by"`
	CreatedByName   *string    `json:"created_by_name"`
	// Hits30d counts the times the front door served the redirect in the
	// last 30 days, today included, up to the last hit flush.
	Hits30d   int64     `json:"hits_30d"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type Input struct {
	SourcePath string `json:"source_path"`
	Target     string `json:"target"`
	Status     int    `json:"status"`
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
	// Homepage marks the entry its language's settings choose as homepage,
	// which is served at the language root. Its own address redirects there.
	Homepage bool
}

// IsHomepage is an SQL condition on the entries row in scope that gives
// EntryRef.Homepage. Like settings.Public it leaves out inactive languages,
// which have no homepage.
const IsHomepage = `EXISTS (SELECT 1 FROM site_language_settings s
	JOIN languages l ON l.code = s.lang AND l.active WHERE s.home_entry_id = entries.id)`

// Language is the part of a language that determines its public URL prefix.
type Language struct {
	Code      string
	URLPrefix string
	IsDefault bool
}

var declaredPathModel = sync.OnceValue(func() *model.Model {
	m, err := types.Model()
	if err != nil {
		panic("declared content model: " + err.Error())
	}
	return m
})

// EntryPath is the Go equivalent of web/src/lib/paths.ts entryPath for the
// content model compiled into this server.
func EntryPath(e EntryRef, langs []Language) string {
	return EntryPathForModel(e, langs, declaredPathModel())
}

// EntryPathForModel is EntryPath for a model a test or store was given. An entry
// of a type that is not declared, or has no URL pattern, has no address: "". Nor
// has an entry in a language langs leaves out.
func EntryPathForModel(e EntryRef, langs []Language, m *model.Model) string {
	home := homePath(e.Lang, langs)
	if home == "" || e.Type == "page" && e.Slug == "home" {
		return home
	}
	t, _ := m.Type(e.Type)
	path := t.EntryPath(e.Slug)
	if path == "" {
		return ""
	}
	if e.Homepage {
		return home
	}
	return home + strings.TrimPrefix(path, "/")
}

// EntryListPath is the address of a type's list page in one language, or ""
// when the type has no separate list page or langs leaves the language out.
func EntryListPath(typ, lang string, langs []Language) string {
	return EntryListPathForModel(typ, lang, langs, declaredPathModel())
}

// EntryListPathForModel is EntryListPath for a model a test or store was given.
func EntryListPathForModel(typ, lang string, langs []Language, m *model.Model) string {
	t, _ := m.Type(typ)
	base, home := t.ListPath(), homePath(lang, langs)
	if base == "" || home == "" {
		return ""
	}
	return home + strings.TrimPrefix(base, "/")
}

// entryListPaths are the list pages of every declared type in one language.
func entryListPaths(lang string, langs []Language, m *model.Model) []string {
	paths := []string{}
	for _, t := range m.Manifest().Types {
		if path := EntryListPathForModel(t.Key, lang, langs, m); path != "" {
			paths = append(paths, path)
		}
	}
	return paths
}

type Store struct {
	pool                  *pgxpool.Pool
	notify                deploy.PublicChangeNotifier
	notFoundWrites        atomic.Uint64
	keepNotFoundEventRows bool
}

func NewStore(pool *pgxpool.Pool, notify deploy.PublicChangeNotifier) *Store {
	return &Store{pool: pool, notify: deploy.RequireNotifier(notify)}
}

// KeepNotFoundEventsForArchive leaves old daily not-found rows to the archive job.
func (s *Store) KeepNotFoundEventsForArchive() *Store {
	s.keepNotFoundEventRows = true
	return s
}

const selectRedirects = `SELECT r.id, r.source_path, r.target, r.status, r.match_kind, r.entry_id,
	r.only_when_missing, r.created_by, u.name,
	coalesce((SELECT sum(h.hits) FROM redirect_hit_days h
		WHERE h.redirect_id = r.id AND h.day > current_date - 30), 0)::bigint,
	r.created_at, r.updated_at
	FROM redirects r LEFT JOIN users u ON u.id = r.created_by`

func scan(row pgx.Row) (Redirect, error) {
	var r Redirect
	err := row.Scan(&r.ID, &r.SourcePath, &r.Target, &r.Status, &r.MatchKind, &r.EntryID,
		&r.OnlyWhenMissing, &r.CreatedBy, &r.CreatedByName, &r.Hits30d, &r.CreatedAt, &r.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return r, ErrNotFound
	}
	r.Params = sourceParams(r.SourcePath)
	return r, err
}

func collect(rows pgx.Rows, err error) ([]Redirect, error) {
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Redirect, error) { return scan(row) })
}

// List returns every redirect, ordered by source path.
func (s *Store) List(ctx context.Context) ([]Redirect, error) {
	return listAll(ctx, s.pool)
}

func listAll(ctx context.Context, q Querier) ([]Redirect, error) {
	return collect(q.Query(ctx, selectRedirects+` ORDER BY r.source_path`))
}

// lockedRules reads every redirect after blocking other writers until tx ends,
// so two saves cannot each pass the loop check and then form a loop together.
// Readers, the front door's reload included, are not blocked.
func lockedRules(ctx context.Context, tx pgx.Tx) ([]Redirect, error) {
	if err := LockTx(ctx, tx); err != nil {
		return nil, err
	}
	return listAll(ctx, tx)
}

// Filter narrows the admin redirect list. Query matches source_path or target
// as a case-insensitive substring, Match is MatchExact or MatchPattern, and
// Status is one redirect status; zero values do not filter.
type Filter struct {
	Query  string
	Match  string
	Status int
	Limit  int
	Offset int
}

// Totals counts redirects for the admin list: Total matches the filter, the
// others count the whole table.
type Totals struct {
	Total   int64 `json:"total"`
	All     int64 `json:"all"`
	Exact   int64 `json:"exact"`
	Pattern int64 `json:"pattern"`
}

const filterSQL = `($1 = '' OR r.source_path ILIKE $1 OR r.target ILIKE $1)
	AND ($2 = '' OR r.match_kind = $2) AND ($3 = 0 OR r.status = $3)`

// ListPage returns one page of redirects for the admin list and the counts
// its filter chips show. It returns a ValidationError for an unknown match
// kind or status.
func (s *Store) ListPage(ctx context.Context, f Filter) ([]Redirect, Totals, error) {
	if f.Match != "" && f.Match != MatchExact && f.Match != MatchPattern {
		return nil, Totals{}, ValidationError{Msg: "match must be exact or pattern", Field: "match"}
	}
	if f.Status != 0 && !validStatus[f.Status] {
		return nil, Totals{}, ValidationError{Msg: "type must be one of 301, 302, 307, 410 or 451", Field: "type"}
	}
	like := ""
	if f.Query != "" {
		like = "%" + likeEscaper.Replace(f.Query) + "%"
	}
	list, err := collect(s.pool.Query(ctx, selectRedirects+` WHERE `+filterSQL+`
		ORDER BY r.source_path LIMIT $4 OFFSET $5`, like, f.Match, f.Status, f.Limit, f.Offset))
	if err != nil {
		return nil, Totals{}, err
	}
	var t Totals
	err = s.pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE `+filterSQL+`), count(*),
		count(*) FILTER (WHERE r.match_kind = 'exact'), count(*) FILTER (WHERE r.match_kind = 'pattern')
		FROM redirects r`, like, f.Match, f.Status).Scan(&t.Total, &t.All, &t.Exact, &t.Pattern)
	return list, t, err
}

func (s *Store) Get(ctx context.Context, id uuid.UUID) (Redirect, error) {
	return scan(s.pool.QueryRow(ctx, selectRedirects+` WHERE r.id = $1`, id))
}

// GetBySourcePath returns the redirect that wins for one site path, with a
// pattern's parameters filled into Target, or ErrNotFound.
func (s *Store) GetBySourcePath(ctx context.Context, path string) (Redirect, error) {
	list, err := collect(s.pool.Query(ctx, selectRedirects+` WHERE r.source_path = $1 OR r.match_kind = 'pattern'`, path))
	if err != nil {
		return Redirect{}, err
	}
	r, target, ok := NewTable(list).Lookup(path)
	if !ok {
		return Redirect{}, ErrNotFound
	}
	r.Target = target
	return r, nil
}

// Saved is a saved redirect and what a visitor to its source would get.
type Saved struct {
	Redirect Redirect
	Check    TestResult
}

// Create saves a redirect added by createdBy, which is nil for a caller
// without a user. It returns a ValidationError for invalid input or a rule
// that would close a redirect loop, and ErrConflict for a taken source path.
func (s *Store) Create(ctx context.Context, in Input, createdBy *uuid.UUID) (Saved, error) {
	if err := in.validate(); err != nil {
		return Saved{}, err
	}
	return s.save(ctx, uuid.Nil, in, "Created redirect '%s'", func(tx pgx.Tx) (uuid.UUID, error) {
		id, err := db.NewID()
		if err != nil {
			return uuid.Nil, err
		}
		err = tx.QueryRow(ctx, `INSERT INTO redirects (id, source_path, target, status, created_by)
			VALUES ($1, $2, $3, $4, $5) RETURNING id`, id, in.SourcePath, in.Target, in.Status, createdBy).Scan(&id)
		return id, err
	})
}

// CreateExactTx creates an exact import redirect, marked OnlyWhenMissing,
// inside the caller's transaction. It returns written=false when the same rule already exists and ErrConflict
// when the source is taken by a different rule. Validation is Create's plus
// a refusal of pattern sources, loop checking is the same as Create, and a
// real write queues the deploy notification in the same transaction.
func (s *Store) CreateExactTx(ctx context.Context, tx pgx.Tx, in Input) (Redirect, bool, error) {
	if err := in.validate(); err != nil {
		return Redirect{}, false, err
	}
	if !ValidExactSitePath(in.SourcePath) {
		return Redirect{}, false, ValidationError{Msg: "source_path must be an exact site path", Field: "source_path"}
	}
	list, err := lockedRules(ctx, tx)
	if err != nil {
		return Redirect{}, false, err
	}
	for _, r := range list {
		if sameSource(r.SourcePath, in.SourcePath) && r.Target == in.Target && r.Status == in.Status {
			return r, false, nil
		}
	}
	if sourceTaken(list, uuid.Nil, in.SourcePath) {
		return Redirect{}, false, ErrConflict
	}
	if patternCovers(list, in.SourcePath) {
		return Redirect{}, false, ValidationError{Msg: "a redirect pattern already matches this source path", Field: "source_path"}
	}
	if err := checkLoop(list, uuid.Nil, in); err != nil {
		return Redirect{}, false, err
	}
	id, err := db.NewID()
	if err != nil {
		return Redirect{}, false, err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO redirects (id, source_path, target, status, only_when_missing)
		VALUES ($1, $2, $3, $4, true)`, id, in.SourcePath, in.Target, in.Status); err != nil {
		return Redirect{}, false, mapErr(err)
	}
	change := deploy.ChangeFor(ctx, fmt.Sprintf("Created redirect '%s'", in.SourcePath))
	if err := s.notify.PublicContentChangedTx(ctx, tx, []string{"redirects"}, change); err != nil {
		return Redirect{}, false, fmt.Errorf("queue publish: %w", err)
	}
	created, err := scan(tx.QueryRow(ctx, selectRedirects+` WHERE r.id = $1`, id))
	return created, true, err
}

// sameSource reports whether two sources differ at most in how their characters
// are encoded, so that they match the same paths.
func sameSource(a, b string) bool {
	a = encodePath(a)
	b = encodePath(b)
	return a == b
}

// sourceTaken reports whether a rule in list other than id has source, which the
// unique index on source_path sees only when both are spelled alike.
func sourceTaken(list []Redirect, id uuid.UUID, source string) bool {
	return slices.ContainsFunc(list, func(r Redirect) bool { return r.ID != id && sameSource(r.SourcePath, source) })
}

func patternCovers(list []Redirect, path string) bool {
	path = encodePath(path)
	for _, r := range list {
		p, ok := parseSource(r.SourcePath)
		if !ok || !p.isPattern() {
			continue
		}
		if _, matches := p.match(path); matches {
			return true
		}
	}
	return false
}

// Update replaces a redirect's rule and clears its entry origin and import
// mark, since the editor now owns it. It returns
// the errors Create does, and ErrNotFound for an unknown id.
func (s *Store) Update(ctx context.Context, id uuid.UUID, in Input) (Saved, error) {
	if err := in.validate(); err != nil {
		return Saved{}, err
	}
	return s.save(ctx, id, in, "Updated redirect '%s'", func(tx pgx.Tx) (uuid.UUID, error) {
		err := tx.QueryRow(ctx, `UPDATE redirects SET source_path = $2, target = $3, status = $4,
			entry_id = NULL, term_id = NULL, only_when_missing = false, updated_at = now() WHERE id = $1 RETURNING id`, id, in.SourcePath, in.Target, in.Status).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return id, ErrNotFound
		}
		return id, err
	})
}

// save runs a redirect write and its deploy notification in one transaction.
// summary is a format with one %s for the redirect's source path.
func (s *Store) save(ctx context.Context, id uuid.UUID, in Input, summary string, write func(pgx.Tx) (uuid.UUID, error)) (Saved, error) {
	return db.InTx(ctx, s.pool, func(tx pgx.Tx) (Saved, error) {
		list, err := lockedRules(ctx, tx)
		if err != nil {
			return Saved{}, err
		}
		if err := checkLoop(list, id, in); err != nil {
			return Saved{}, err
		}
		savedID, err := write(tx)
		if err != nil {
			return Saved{}, mapErr(err)
		}
		if sourceTaken(list, savedID, in.SourcePath) {
			return Saved{}, ErrConflict
		}
		r, err := scan(tx.QueryRow(ctx, selectRedirects+` WHERE r.id = $1`, savedID))
		if err != nil {
			return Saved{}, err
		}
		change := deploy.ChangeFor(ctx, fmt.Sprintf(summary, r.SourcePath))
		if err := s.notify.PublicContentChangedTx(ctx, tx, []string{"redirects"}, change); err != nil {
			return Saved{}, fmt.Errorf("queue publish: %w", err)
		}
		check, err := checkRule(ctx, tx, NewTable(withRule(list, r)), r)
		return Saved{Redirect: r, Check: check}, err
	})
}

func (s *Store) Delete(ctx context.Context, id uuid.UUID) (Redirect, error) {
	return db.InTx(ctx, s.pool, func(tx pgx.Tx) (Redirect, error) {
		deleted := Redirect{ID: id}
		err := tx.QueryRow(ctx, `DELETE FROM redirects WHERE id = $1 RETURNING source_path`, id).Scan(&deleted.SourcePath)
		if errors.Is(err, pgx.ErrNoRows) {
			return Redirect{}, ErrNotFound
		}
		if err != nil {
			return Redirect{}, err
		}
		change := deploy.ChangeFor(ctx, fmt.Sprintf("Deleted redirect '%s'", deleted.SourcePath))
		if err := s.notify.PublicContentChangedTx(ctx, tx, []string{"redirects"}, change); err != nil {
			return Redirect{}, fmt.Errorf("queue publish: %w", err)
		}
		return deleted, nil
	})
}

// Querier runs a query; pgx.Tx and *pgxpool.Pool both satisfy it.
type Querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// ActiveLanguages returns the languages visitors can open. An entry or term in
// another language has no address among them. Code that writes or removes a
// redirect, or reserves an address, takes AllLanguages.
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
// itself (a language home or content type list), so the entry can never be served there.
func EntryPathReserved(e EntryRef, langs []Language) bool {
	return EntryPathReservedForModel(e, langs, declaredPathModel())
}

// EntryPathReservedForModel is EntryPathReserved for a model a test or store was given.
func EntryPathReservedForModel(e EntryRef, langs []Language, m *model.Model) bool {
	if e.Type == "page" && e.Slug == "home" {
		return false
	}
	path := EntryPathForModel(e, langs, m)
	for _, lang := range langs {
		if path == homePath(lang.Code, langs) || slices.Contains(entryListPaths(lang.Code, langs, m), path) {
			return true
		}
	}
	return false
}

// RecordEntryMoveTx records a permanent redirect when a published entry moves.
// It only changes redirects earlier moves of the same entry created, unless
// manageRedirects is set; a redirect anyone else owns at the new path fails the
// move with a ValidationError. A pattern stays in charge of the addresses it
// covers: one that matches the new path fails the move even with manageRedirects,
// and one that matches the old path keeps it, so no redirect is recorded. The
// redirect stays under the URL prefix of the entry's language while that language
// is switched off. A redirect counts in any
// spelling of its source, such as "/%61bout/" for "/about/". A move into another
// language that is switched off records none and leaves those that lead to the
// old address as they are: visitors can't open the new one.
func RecordEntryMoveTx(ctx context.Context, tx pgx.Tx, entryID uuid.UUID, before, after EntryRef, manageRedirects bool) error {
	return RecordEntryMoveForModelTx(ctx, tx, entryID, before, after, manageRedirects, declaredPathModel())
}

// RecordEntryMoveForModelTx is RecordEntryMoveTx for a model a test or store was given.
func RecordEntryMoveForModelTx(ctx context.Context, tx pgx.Tx, entryID uuid.UUID, before, after EntryRef, manageRedirects bool, m *model.Model) error {
	if before == after {
		return nil
	}
	langs, err := AllLanguages(ctx, tx)
	if err != nil {
		return err
	}

	from := EntryPathForModel(before, langs, m)
	to := EntryPathForModel(after, langs, m)
	// An entry whose type has no pages has no address to send anyone to.
	if from == to || to == "" {
		return nil
	}
	if before.Type == "page" && before.Slug == "home" {
		// The language root serves the homepage chosen in the settings, whatever
		// its slug, so it is not the old address of this page. The root of a
		// switched-off language can be the address of a page in the default one.
		var keepRoot bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM entries
			WHERE lang = $1 AND status = 'published' AND type = ANY($2) AND `+IsHomepage+`)
			OR EXISTS (SELECT 1 FROM languages WHERE code = $1 AND NOT active)`,
			before.Lang, m.PageTypeKeys()).Scan(&keepRoot); err != nil {
			return err
		}
		if keepRoot {
			from = ""
		}
	}
	rules, err := lockAddressRulesTx(ctx, tx)
	if err != nil {
		return err
	}
	// The page now lives at `to`: a redirect away from it would loop (a -> b, then b -> a).
	if err := freeAddressTx(ctx, tx, rules, entryID, to, manageRedirects); err != nil {
		return err
	}
	if before.Lang != after.Lang {
		active, err := ActiveLanguages(ctx, tx)
		if err != nil {
			return err
		}
		if homePath(after.Lang, active) == "" {
			return nil
		}
	}
	// Collapse chains: anything that pointed at the old path now points at the new one.
	if _, err := tx.Exec(ctx, `UPDATE redirects SET target = $2, updated_at = now()
		WHERE target = $1 AND ($4 OR entry_id = $3)`, from, to, entryID, manageRedirects); err != nil {
		return err
	}
	if from == "" || EntryPathReservedForModel(before, langs, m) {
		return nil
	}
	_, err = redirectAddressTx(ctx, tx, rules, addressMove{from: from, to: to, entryID: &entryID})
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
	if s.keepNotFoundEventRows {
		_, err := s.pool.Exec(ctx, `WITH ranked AS (
			SELECT path, row_number() OVER (ORDER BY hits DESC, last_seen DESC, path) AS keep_rank
			FROM not_found_log
		)
		DELETE FROM not_found_log USING ranked
		WHERE not_found_log.path = ranked.path AND ranked.keep_rank > $1`, notFoundLogCap)
		return err
	}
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

var validStatus = map[int]bool{301: true, 302: true, 307: true, 410: true, 451: true}

func (in Input) validate() error {
	if !validSitePath(in.SourcePath) {
		return ValidationError{Msg: "source_path must be a site path starting with /", Field: "source_path"}
	}
	p, ok := parseSource(in.SourcePath)
	if !ok || strings.HasSuffix(in.SourcePath, "!") {
		return ValidationError{Msg: "source_path must be a site path; a pattern uses :name segments and may end in /*", Field: "source_path"}
	}
	if EscapedTwice(PagePath(in.SourcePath)) {
		return ValidationError{Msg: "source_path must not be escaped twice, as /%2561bout/ is; the site has no page there", Field: "source_path"}
	}
	if !validInputTarget(p, in.Target) {
		return ValidationError{Msg: "target must be a site path or an absolute http(s) URL", Field: "target"}
	}
	if !validStatus[in.Status] {
		return ValidationError{Msg: "status must be one of 301, 302, 307, 410 or 451", Field: "status"}
	}
	if sendsLocation(in.Status) && targetMatchedBySource(p, in.Target) {
		return ValidationError{Msg: "target must not be matched by source_path", Field: "target"}
	}
	return nil
}

func sendsLocation(status int) bool {
	return status == 301 || status == 302 || status == 307
}

func targetMatchedBySource(p sourcePattern, target string) bool {
	targetPath, local := localTargetPath(target)
	if !local {
		return false
	}
	for _, path := range lookupPaths(targetPath) {
		if _, matched := p.match(path); matched {
			return true
		}
	}
	return false
}

// TargetMatchesPath reports whether a visitor sent to target is back at the rule
// for path, because the front door looks target up as path. It ignores how
// characters are encoded, and a query or fragment because the front door matches
// only the path.
func TargetMatchesPath(target, path string) bool {
	targetPath, local := localTargetPath(target)
	path = encodePath(path)
	paths := lookupPaths(targetPath)
	return local && slices.Contains(paths[:], path)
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

// ValidSitePath reports whether path is a site path a redirect can match.
func ValidSitePath(path string) bool {
	return validSitePath(path)
}

// ValidExactSitePath reports whether path is a site path that matches exactly
// one address, rather than a redirect pattern.
func ValidExactSitePath(path string) bool {
	if !validSitePath(path) || strings.HasSuffix(path, "!") {
		return false
	}
	p, ok := parseSource(path)
	return ok && !p.isPattern()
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

// validInputTarget allows a source's parameters only in the target's path, so
// a request cannot choose the host, query or fragment.
func validInputTarget(p sourcePattern, target string) bool {
	if strings.Contains(target, ":splat") && !p.splat {
		return false
	}
	if !p.isPattern() {
		return ValidTarget(target)
	}
	if tokensOutsidePath(target, p.params) {
		return false
	}
	placeholders := map[string]string{}
	for _, name := range p.params {
		placeholders[name] = name
	}
	expanded, ok := expandTarget(target, placeholders)
	return ok && ValidTarget(expanded)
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
