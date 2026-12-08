// Package terms stores categories and tags and their entry assignments.
package terms

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/content"
)

var (
	ErrNotFound = errors.New("not found")
	ErrConflict = errors.New("a term with this taxonomy, language and slug already exists")

	errGroupConflict = conflictError("the translation group already has a term in this language")
)

// conflictError is an ErrConflict with its own message for API callers.
type conflictError string

func (e conflictError) Error() string      { return string(e) }
func (conflictError) Is(target error) bool { return target == ErrConflict }

// ValidationError is safe to show to API callers. Field names the input field
// the message belongs to, or is empty when no single field is known.
type ValidationError struct {
	Msg   string
	Field string
}

func (e ValidationError) Error() string { return e.Msg }

type Term struct {
	ID               uuid.UUID  `json:"id"`
	Taxonomy         string     `json:"taxonomy"`
	Lang             string     `json:"lang"`
	Slug             string     `json:"slug"`
	Name             string     `json:"name"`
	Description      string     `json:"description"`
	TranslationGroup uuid.UUID  `json:"translation_group"`
	ParentID         *uuid.UUID `json:"parent_id,omitempty"`
	CreatedAt        time.Time  `json:"created_at"`
	UpdatedAt        time.Time  `json:"updated_at"`
}

// Summary is the term shape embedded in a public entry response.
type Summary = content.TermSummary

// CountedTerm is a public term with its number of published entries.
type CountedTerm struct {
	Term
	Count int64 `json:"count"`
}

// Input is what the admin API accepts for creating or replacing a term.
type Input struct {
	Taxonomy         string     `json:"taxonomy"`
	Lang             string     `json:"lang"`
	Slug             string     `json:"slug"`
	Name             string     `json:"name"`
	Description      string     `json:"description"`
	TranslationGroup *uuid.UUID `json:"translation_group,omitempty"`
	ParentID         *uuid.UUID `json:"parent_id,omitempty"`
}

// PublicChangeNotifier is told, inside the same transaction, that published
// content changed.
type PublicChangeNotifier interface {
	PublicContentChangedTx(ctx context.Context, tx pgx.Tx, tags []string) error
}

type Store struct {
	pool   *pgxpool.Pool
	notify PublicChangeNotifier
}

func NewStore(pool *pgxpool.Pool, notify PublicChangeNotifier) *Store {
	return &Store{pool: pool, notify: notify}
}

const cols = `id, taxonomy, lang, slug, name, description, translation_group, parent_id, created_at, updated_at`
const tcols = `t.id, t.taxonomy, t.lang, t.slug, t.name, t.description, t.translation_group, t.parent_id, t.created_at, t.updated_at`

func scan(row pgx.Row) (Term, error) {
	var t Term
	err := row.Scan(&t.ID, &t.Taxonomy, &t.Lang, &t.Slug, &t.Name, &t.Description,
		&t.TranslationGroup, &t.ParentID, &t.CreatedAt, &t.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return t, ErrNotFound
	}
	return t, err
}

func collect(rows pgx.Rows, err error) ([]Term, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Term{}
	for rows.Next() {
		term, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, term)
	}
	return out, rows.Err()
}

// List returns admin terms; empty taxonomy or lang means all.
func (s *Store) List(ctx context.Context, taxonomy, lang string, limit, offset int) ([]Term, error) {
	if err := validateTaxonomyFilter(taxonomy); err != nil {
		return nil, err
	}
	limit, offset = normalizePagination(limit, offset)
	return collect(s.pool.Query(ctx, `SELECT `+cols+` FROM terms
		WHERE ($1 = '' OR taxonomy = $1) AND ($2 = '' OR lang = $2)
		ORDER BY taxonomy, lang, name, id
		LIMIT $3 OFFSET $4`, taxonomy, lang, limit, offset))
}

func (s *Store) Get(ctx context.Context, id uuid.UUID) (Term, error) {
	return scan(s.pool.QueryRow(ctx, `SELECT `+cols+` FROM terms WHERE id = $1`, id))
}

// ListPublic returns terms with counts of published entries only.
func (s *Store) ListPublic(ctx context.Context, taxonomy, lang string, limit, offset int) ([]CountedTerm, error) {
	if err := validateTaxonomyFilter(taxonomy); err != nil {
		return nil, err
	}
	limit, offset = normalizePagination(limit, offset)
	rows, err := s.pool.Query(ctx, `SELECT `+tcols+`, count(e.id)::bigint
		FROM terms t
		LEFT JOIN entry_terms et ON et.term_id = t.id
		LEFT JOIN entries e ON e.id = et.entry_id AND e.status = 'published' AND e.lang = t.lang
		WHERE ($1 = '' OR t.taxonomy = $1) AND ($2 = '' OR t.lang = $2)
		GROUP BY t.id
		ORDER BY t.taxonomy, t.lang, t.name, t.id
		LIMIT $3 OFFSET $4`, taxonomy, lang, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []CountedTerm{}
	for rows.Next() {
		var term CountedTerm
		if err := rows.Scan(&term.ID, &term.Taxonomy, &term.Lang, &term.Slug, &term.Name, &term.Description,
			&term.TranslationGroup, &term.ParentID, &term.CreatedAt, &term.UpdatedAt, &term.Count); err != nil {
			return nil, err
		}
		out = append(out, term)
	}
	return out, rows.Err()
}

// GetPublic returns one term by its public taxonomy/language/slug identity.
func (s *Store) GetPublic(ctx context.Context, taxonomy, lang, slug string) (Term, error) {
	if taxonomy != "category" && taxonomy != "tag" {
		return Term{}, ErrNotFound
	}
	return scan(s.pool.QueryRow(ctx, `SELECT `+cols+` FROM terms
		WHERE taxonomy = $1 AND lang = $2 AND slug = $3`, taxonomy, lang, slug))
}

// ListEntries returns published entries assigned to the term, newest first.
func (s *Store) ListEntries(ctx context.Context, termID uuid.UUID, limit, offset int) ([]content.Entry, error) {
	limit, offset = normalizePagination(limit, offset)
	rows, err := s.pool.Query(ctx, `SELECT e.id, e.type, e.slug, e.lang, e.translation_group, e.author_id,
		e.status, e.title, e.body, e.seo, e.published_at, e.created_at, e.updated_at
		FROM entries e
		JOIN entry_terms et ON et.entry_id = e.id
		JOIN terms t ON t.id = et.term_id AND t.lang = e.lang
		WHERE et.term_id = $1 AND e.status = 'published'
		ORDER BY e.published_at DESC, e.created_at DESC, e.id
		LIMIT $2 OFFSET $3`, termID, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []content.Entry{}
	for rows.Next() {
		var e content.Entry
		if err := rows.Scan(&e.ID, &e.Type, &e.Slug, &e.Lang, &e.TranslationGroup, &e.AuthorID, &e.Status,
			&e.Title, &e.Body, &e.SEO, &e.PublishedAt, &e.CreatedAt, &e.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// EntryTerms returns the full terms assigned to an entry for the admin API.
func (s *Store) EntryTerms(ctx context.Context, entryID uuid.UUID) ([]Term, error) {
	return collect(s.pool.Query(ctx, `SELECT `+tcols+`
		FROM terms t JOIN entry_terms et ON et.term_id = t.id
		WHERE et.entry_id = $1 ORDER BY t.taxonomy, t.name`, entryID))
}

func (s *Store) Create(ctx context.Context, in Input) (Term, error) {
	if err := in.validate(); err != nil {
		return Term{}, err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Term{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	group := uuid.New()
	if in.TranslationGroup != nil {
		if err := validateGroupTx(ctx, tx, *in.TranslationGroup, in.Taxonomy); err != nil {
			return Term{}, err
		}
		group = *in.TranslationGroup
	}
	if err := validateParentTx(ctx, tx, nil, in); err != nil {
		return Term{}, err
	}
	term, err := scan(tx.QueryRow(ctx, `INSERT INTO terms
		(id, taxonomy, lang, slug, name, description, translation_group, parent_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8) RETURNING `+cols,
		uuid.New(), in.Taxonomy, in.Lang, in.Slug, in.Name, in.Description, group, in.ParentID))
	if err != nil {
		return Term{}, mapErr(err)
	}
	if s.notify != nil {
		// Sitemaps carry list:post:<lang> for every language; translations'
		// archives link the new term as an hreflang alternate.
		tags, err := termTagsTx(ctx, tx, `SELECT id FROM terms
			WHERE translation_group = $1 AND id <> $2 ORDER BY id`, group, term.ID)
		if err != nil {
			return Term{}, err
		}
		tags = append(tags, "list:post:"+term.Lang)
		if err := s.notify.PublicContentChangedTx(ctx, tx, tags); err != nil {
			return Term{}, fmt.Errorf("queue publish: %w", err)
		}
	}
	return term, tx.Commit(ctx)
}

func (s *Store) Update(ctx context.Context, id uuid.UUID, in Input) (Term, error) {
	if err := in.validate(); err != nil {
		return Term{}, err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Term{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	before, err := scan(tx.QueryRow(ctx, `SELECT `+cols+` FROM terms WHERE id = $1 FOR UPDATE`, id))
	if err != nil {
		return Term{}, err
	}
	if before.Taxonomy != in.Taxonomy || before.Lang != in.Lang {
		var linked bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM entry_terms WHERE term_id = $1)
			OR EXISTS (SELECT 1 FROM terms WHERE parent_id = $1)`, id).Scan(&linked); err != nil {
			return Term{}, err
		}
		if linked {
			return Term{}, ValidationError{Msg: "cannot change taxonomy or language while entries or child terms are linked"}
		}
	}
	group := before.TranslationGroup
	if in.TranslationGroup != nil && *in.TranslationGroup != before.TranslationGroup {
		if err := validateGroupTx(ctx, tx, *in.TranslationGroup, in.Taxonomy); err != nil {
			return Term{}, err
		}
		group = *in.TranslationGroup
	} else if before.Taxonomy != in.Taxonomy {
		if err := lockGroupTx(ctx, tx, group); err != nil {
			return Term{}, err
		}
		var otherTaxonomy bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM terms
			WHERE translation_group = $1 AND id <> $2 AND taxonomy <> $3)`, group, id, in.Taxonomy).Scan(&otherTaxonomy); err != nil {
			return Term{}, err
		}
		if otherTaxonomy {
			return Term{}, ValidationError{Msg: "translation_group belongs to another taxonomy", Field: "translation_group"}
		}
	}
	if err := validateParentTx(ctx, tx, &id, in); err != nil {
		return Term{}, err
	}
	after, err := scan(tx.QueryRow(ctx, `UPDATE terms SET taxonomy = $2, lang = $3, slug = $4,
		name = $5, description = $6, parent_id = $7, translation_group = $8, updated_at = now()
		WHERE id = $1 RETURNING `+cols,
		id, in.Taxonomy, in.Lang, in.Slug, in.Name, in.Description, in.ParentID, group))
	if err != nil {
		return Term{}, mapErr(err)
	}
	tags := tagsForUpdate(before, after)
	if before.TranslationGroup != after.TranslationGroup {
		// Archives in both groups list this term among their translations.
		siblings, err := termTagsTx(ctx, tx, `SELECT id FROM terms
			WHERE translation_group = ANY($1) AND id <> $2 ORDER BY id`,
			[]uuid.UUID{before.TranslationGroup, after.TranslationGroup}, id)
		if err != nil {
			return Term{}, err
		}
		tags = append(tags, siblings...)
	}
	if len(tags) > 0 && s.notify != nil {
		if err := s.notify.PublicContentChangedTx(ctx, tx, tags); err != nil {
			return Term{}, fmt.Errorf("queue publish: %w", err)
		}
	}
	return after, tx.Commit(ctx)
}

func (s *Store) Delete(ctx context.Context, id uuid.UUID) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	term, err := scan(tx.QueryRow(ctx, `SELECT `+cols+` FROM terms WHERE id = $1 FOR UPDATE`, id))
	if err != nil {
		return err
	}
	// Children lose their parent through ON DELETE SET NULL.
	children, err := termTagsTx(ctx, tx, `SELECT id FROM terms WHERE parent_id = $1 ORDER BY id`, id)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM terms WHERE id = $1`, id); err != nil {
		return err
	}
	if s.notify != nil {
		tags := append([]string{"term:" + id.String(), "list:post:" + term.Lang}, children...)
		if err := s.notify.PublicContentChangedTx(ctx, tx, tags); err != nil {
			return fmt.Errorf("queue publish: %w", err)
		}
	}
	return tx.Commit(ctx)
}

// SetEntryTerms replaces an entry's term set. Every term must use the entry's
// language. Published entries invalidate their own page and only the term
// archives whose membership changed.
func (s *Store) SetEntryTerms(ctx context.Context, entryID uuid.UUID, termIDs []uuid.UUID) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var entryLang, entryStatus string
	err = tx.QueryRow(ctx, `SELECT lang, status FROM entries WHERE id = $1 FOR UPDATE`, entryID).Scan(&entryLang, &entryStatus)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}

	wanted := uniqueUUIDs(termIDs)
	if len(wanted) > maxEntryTerms {
		return ValidationError{Msg: fmt.Sprintf("an entry can have at most %d terms", maxEntryTerms), Field: "term_ids"}
	}
	var found, sameLang int
	if err := tx.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE lang = $2)
		FROM (SELECT lang FROM terms WHERE id = ANY($1) FOR SHARE) t`, wanted, entryLang).Scan(&found, &sameLang); err != nil {
		return err
	}
	if found != len(wanted) {
		return ValidationError{Msg: "unknown term id", Field: "term_ids"}
	}
	if sameLang != found {
		return ValidationError{Msg: "terms must use the entry's language", Field: "term_ids"}
	}

	rows, err := tx.Query(ctx, `SELECT term_id FROM entry_terms WHERE entry_id = $1`, entryID)
	if err != nil {
		return err
	}
	existing := map[uuid.UUID]bool{}
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		existing[id] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	wantedSet := make(map[uuid.UUID]bool, len(wanted))
	for _, id := range wanted {
		wantedSet[id] = true
	}
	added, removed := []uuid.UUID{}, []uuid.UUID{}
	for _, id := range wanted {
		if !existing[id] {
			added = append(added, id)
		}
	}
	for id := range existing {
		if !wantedSet[id] {
			removed = append(removed, id)
		}
	}
	for _, id := range removed {
		if _, err := tx.Exec(ctx, `DELETE FROM entry_terms WHERE entry_id = $1 AND term_id = $2`, entryID, id); err != nil {
			return err
		}
	}
	for _, id := range added {
		if _, err := tx.Exec(ctx, `INSERT INTO entry_terms (entry_id, term_id) VALUES ($1, $2)`, entryID, id); err != nil {
			return err
		}
	}

	if entryStatus == "published" && len(added)+len(removed) > 0 && s.notify != nil {
		sortUUIDs(added)
		sortUUIDs(removed)
		tags := []string{"entry:" + entryID.String()}
		for _, id := range added {
			tags = append(tags, "term:"+id.String())
		}
		for _, id := range removed {
			tags = append(tags, "term:"+id.String())
		}
		if err := s.notify.PublicContentChangedTx(ctx, tx, tags); err != nil {
			return fmt.Errorf("queue publish: %w", err)
		}
	}
	return tx.Commit(ctx)
}

func tagsForUpdate(before, after Term) []string {
	changed := before.Taxonomy != after.Taxonomy || before.Lang != after.Lang || before.Slug != after.Slug ||
		before.Name != after.Name || before.Description != after.Description || !sameUUIDPtr(before.ParentID, after.ParentID) ||
		before.TranslationGroup != after.TranslationGroup
	if !changed {
		return nil
	}
	tags := []string{"term:" + after.ID.String()}
	if before.Name != after.Name || before.Lang != after.Lang {
		tags = append(tags, "list:post:"+after.Lang)
		if before.Lang != after.Lang {
			tags = append(tags, "list:post:"+before.Lang)
		}
	}
	return tags
}

func sameUUIDPtr(a, b *uuid.UUID) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// termTagsTx returns a term:<id> cache tag for each term id the query selects.
func termTagsTx(ctx context.Context, tx pgx.Tx, query string, args ...any) ([]string, error) {
	rows, err := tx.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	tags := []string{}
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		tags = append(tags, "term:"+id.String())
	}
	return tags, rows.Err()
}

// lockGroupTx serialises writes that check a translation group's taxonomy, so
// two concurrent writes cannot each pass the check and mix taxonomies.
func lockGroupTx(ctx context.Context, tx pgx.Tx, group uuid.UUID) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1::text, 0))`, group)
	return err
}

func validateGroupTx(ctx context.Context, tx pgx.Tx, group uuid.UUID, taxonomy string) error {
	if err := lockGroupTx(ctx, tx, group); err != nil {
		return err
	}
	var exists, otherTaxonomy bool
	if err := tx.QueryRow(ctx, `SELECT count(*) > 0, coalesce(bool_or(taxonomy <> $2), false)
		FROM terms WHERE translation_group = $1`, group, taxonomy).Scan(&exists, &otherTaxonomy); err != nil {
		return err
	}
	if !exists {
		return ValidationError{Msg: "translation_group does not exist", Field: "translation_group"}
	}
	if otherTaxonomy {
		return ValidationError{Msg: "translation_group belongs to another taxonomy", Field: "translation_group"}
	}
	return nil
}

func validateParentTx(ctx context.Context, tx pgx.Tx, selfID *uuid.UUID, in Input) error {
	if in.ParentID == nil {
		return nil
	}
	if selfID != nil && *selfID == *in.ParentID {
		return ValidationError{Msg: "a term cannot be its own parent", Field: "parent_id"}
	}
	var taxonomy, lang string
	err := tx.QueryRow(ctx, `SELECT taxonomy, lang FROM terms WHERE id = $1`, *in.ParentID).Scan(&taxonomy, &lang)
	if errors.Is(err, pgx.ErrNoRows) {
		return ValidationError{Msg: "parent_id does not exist", Field: "parent_id"}
	}
	if err != nil {
		return err
	}
	if taxonomy != in.Taxonomy || lang != in.Lang {
		return ValidationError{Msg: "parent term must use the same taxonomy and language", Field: "parent_id"}
	}
	if selfID != nil {
		var cycle bool
		err := tx.QueryRow(ctx, `WITH RECURSIVE ancestors AS (
			SELECT id, parent_id, ARRAY[id] AS path FROM terms WHERE id = $1
			UNION ALL
			SELECT t.id, t.parent_id, array_append(a.path, t.id)
			FROM terms t
			JOIN ancestors a ON t.id = a.parent_id
			WHERE t.id <> ALL (a.path)
		) SELECT EXISTS (SELECT 1 FROM ancestors WHERE id = $2)`, *in.ParentID, *selfID).Scan(&cycle)
		if err != nil {
			return err
		}
		if cycle {
			return ValidationError{Msg: "parent term would create a cycle", Field: "parent_id"}
		}
	}
	return nil
}

var slugRe = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

func (in *Input) validate() error {
	switch {
	case in.Taxonomy != "category" && in.Taxonomy != "tag":
		return ValidationError{Msg: "taxonomy must be category or tag", Field: "taxonomy"}
	case !slugRe.MatchString(in.Slug) || len(in.Slug) > 200:
		return ValidationError{Msg: "slug must be lowercase letters, digits and single dashes", Field: "slug"}
	case in.Lang == "":
		return ValidationError{Msg: "lang is required", Field: "lang"}
	case in.Name == "" || len(in.Name) > 200:
		return ValidationError{Msg: "name is required (at most 200 characters)", Field: "name"}
	}
	return nil
}

func validateTaxonomyFilter(taxonomy string) error {
	if taxonomy != "" && taxonomy != "category" && taxonomy != "tag" {
		return ValidationError{Msg: "taxonomy must be category or tag", Field: "taxonomy"}
	}
	return nil
}

const (
	maxEntryTerms    = 100
	defaultListLimit = 50
	maxListLimit     = 100
)

func normalizePagination(limit, offset int) (int, int) {
	if limit <= 0 {
		limit = defaultListLimit
	}
	if limit > maxListLimit {
		limit = maxListLimit
	}
	if offset < 0 {
		offset = 0
	}
	return limit, offset
}

func uniqueUUIDs(ids []uuid.UUID) []uuid.UUID {
	seen := make(map[uuid.UUID]bool, len(ids))
	out := make([]uuid.UUID, 0, len(ids))
	for _, id := range ids {
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

func sortUUIDs(ids []uuid.UUID) {
	sort.Slice(ids, func(i, j int) bool { return ids[i].String() < ids[j].String() })
}

func mapErr(err error) error {
	if err == nil {
		return nil
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "23505":
			if pgErr.ConstraintName == "terms_translation_group_lang" {
				return errGroupConflict
			}
			return ErrConflict
		case "23503":
			return ValidationError{Msg: "unknown language", Field: "lang"}
		case "23514":
			return ValidationError{Msg: "invalid term"}
		}
	}
	return err
}
