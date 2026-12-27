package terms

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/content"
	"gocms/api/internal/db"
	"gocms/api/internal/deploy"
	"gocms/api/internal/model"
	"gocms/api/internal/redirects"
)

// AdminTerm is a term as the admin list shows it.
type AdminTerm struct {
	Term
	Position int `json:"position"`
	// EntryCount counts entries in the term's language that are not in the trash.
	EntryCount int64 `json:"entry_count"`
	// Languages lists every language of the term's translation group, the term's own included.
	Languages        []string         `json:"languages"`
	SearchAppearance SearchAppearance `json:"search_appearance"`
}

// AdminFilter selects terms for the admin list. Empty strings match every
// term; Q matches name or slug; Unused keeps only terms with no entries.
type AdminFilter struct {
	Taxonomy, Lang, Q string
	Unused            bool
	Limit, Offset     int
}

const maxBulkTerms = 100

var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

// entryCount goes by the entry's live terms, language and type: a working draft
// changes the count when it is published.
var entryCount = `(SELECT count(*) FROM entry_terms et
	JOIN entries e ON e.id = et.entry_id AND e.lang = t.lang AND e.status <> 'trash'
	WHERE et.term_id = t.id AND ` + model.TermCounts("t.taxonomy", "e.type", "$6") + `)`

var adminWhere = `($1 = '' OR t.taxonomy = $1) AND ($2 = '' OR t.lang = $2)
	AND ($3 = '' OR t.name ILIKE $3 OR t.slug ILIKE $3)
	AND (NOT $4 OR ` + entryCount + ` = 0) AND t.taxonomy = ANY($5)`

// ListAdmin returns one page of terms in taxonomy, language and manual order,
// and the number of terms that match the filter across all pages.
func (s *Store) ListAdmin(ctx context.Context, f AdminFilter) ([]AdminTerm, int64, error) {
	if err := s.validateTaxonomyFilter(f.Taxonomy); err != nil {
		return nil, 0, err
	}
	switch {
	case utf8.RuneCountInString(f.Q) > content.MaxListQuery:
		return nil, 0, ValidationError{Msg: fmt.Sprintf("q must be at most %d characters", content.MaxListQuery), Field: "q"}
	case !utf8.ValidString(f.Q) || strings.ContainsRune(f.Q, 0):
		return nil, 0, ValidationError{Msg: "q must be valid text", Field: "q"}
	}
	pattern := ""
	if f.Q != "" {
		pattern = "%" + likeEscaper.Replace(f.Q) + "%"
	}
	limit, offset := normalizePagination(f.Limit, f.Offset)
	var total int64
	where := []any{f.Taxonomy, f.Lang, pattern, f.Unused, s.TaxonomyKeys(), s.model.TaxonomyTypes()}
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM terms t WHERE `+adminWhere, where...).Scan(&total); err != nil {
		return nil, 0, err
	}
	// The languages subquery deliberately spans the translation group.
	rows, err := s.pool.Query(ctx, `SELECT `+tcols+`, t.position, `+entryCount+`,
		ARRAY(SELECT g.lang FROM terms g WHERE g.translation_group = t.translation_group ORDER BY g.lang)
		FROM terms t WHERE `+adminWhere+`
		ORDER BY t.taxonomy, t.lang, t.position, t.name, t.id
		LIMIT $7 OFFSET $8`, append(where, limit, offset)...)
	if err != nil {
		return nil, 0, err
	}
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (AdminTerm, error) {
		var t AdminTerm
		err := row.Scan(&t.ID, &t.Taxonomy, &t.Lang, &t.Slug, &t.Name, &t.Description, &t.SEO,
			&t.TranslationGroup, &t.ParentID, &t.CreatedAt, &t.UpdatedAt, &t.Position, &t.EntryCount, &t.Languages)
		t.SearchAppearance = searchAppearance(t.SEO)
		if !s.nested(t.Taxonomy) {
			t.ParentID = nil
		}
		return t, err
	})
	if err != nil {
		return nil, 0, err
	}
	return list, total, nil
}

func validateBulkIDs(ids []uuid.UUID) ([]uuid.UUID, error) {
	unique := uniqueUUIDs(ids)
	if len(unique) == 0 || len(unique) > maxBulkTerms {
		return nil, ValidationError{Msg: fmt.Sprintf("term_ids must list 1 to %d terms", maxBulkTerms), Field: "term_ids"}
	}
	return unique, nil
}

// Move stores the admin order of terms: each term's position becomes its index
// in ids. All terms must share one taxonomy and language. Terms not listed
// keep their position and can tie with listed ones, so callers send every term
// of the list being ordered. The public site does not use the position.
func (s *Store) Move(ctx context.Context, ids []uuid.UUID) error {
	unique, err := validateBulkIDs(ids)
	if err != nil {
		return err
	}
	if len(unique) != len(ids) {
		return ValidationError{Msg: "term_ids must not repeat a term", Field: "term_ids"}
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var found, kinds int
		if err := tx.QueryRow(ctx, `SELECT count(*), count(DISTINCT (taxonomy, lang))
			FROM (SELECT taxonomy, lang FROM terms WHERE id = ANY($1) AND taxonomy = ANY($2) FOR UPDATE) t`, ids, s.TaxonomyKeys()).Scan(&found, &kinds); err != nil {
			return err
		}
		if found != len(ids) {
			return ValidationError{Msg: "unknown term id", Field: "term_ids"}
		}
		if kinds != 1 {
			return ValidationError{Msg: "terms must share one taxonomy and language", Field: "term_ids"}
		}
		_, err := tx.Exec(ctx, `UPDATE terms t SET position = o.pos - 1
			FROM unnest($1::uuid[]) WITH ORDINALITY AS o(id, pos) WHERE t.id = o.id`, ids)
		return err
	})
}

// BulkDelete deletes every listed term in one transaction, with the redirects
// Delete records. An unknown id is a ValidationError and deletes nothing.
func (s *Store) BulkDelete(ctx context.Context, ids []uuid.UUID, manageRedirects bool) error {
	ids, err := validateBulkIDs(ids)
	if err != nil {
		return err
	}
	return retryTaggedLate(func() error {
		return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
			if err := redirects.LockAddressesTx(ctx, tx); err != nil {
				return err
			}
			if err := lockTaggedEntriesTx(ctx, tx, ids); err != nil {
				return err
			}
			if err := lockWithChildrenTx(ctx, tx, ids); err != nil {
				return err
			}
			if err := lockLateEntriesTx(ctx, tx, ids); err != nil {
				return err
			}
			deleted, err := s.collect(tx.Query(ctx, `SELECT `+cols+` FROM terms
			WHERE id = ANY($1) AND taxonomy = ANY($2) ORDER BY lang, id FOR UPDATE`, ids, s.TaxonomyKeys()))
			if err != nil {
				return err
			}
			if len(deleted) != len(ids) {
				return ValidationError{Msg: "unknown term id", Field: "term_ids"}
			}
			return s.deleteTx(ctx, tx, deleted, manageRedirects)
		})
	})
}

// deleteTx deletes the locked terms, sorted by language, and redirects each
// one's archive address, and the pages it has, to redirects.DeletedTermTarget.
func (s *Store) deleteTx(ctx context.Context, tx pgx.Tx, deleted []Term, manageRedirects bool) error {
	configured, err := redirects.AllLanguages(ctx, tx)
	if err != nil {
		return err
	}
	ids := make([]uuid.UUID, 0, len(deleted))
	var langs []string
	for _, term := range deleted {
		ids = append(ids, term.ID)
		langs = append(langs, term.Lang)
		if err := s.recordDeleteTx(ctx, tx, configured, term, manageRedirects); err != nil {
			return err
		}
	}
	langs = slices.Compact(langs)
	// Children lose their parent through ON DELETE SET NULL.
	tags, err := termTagsTx(ctx, tx, `SELECT id FROM terms
		WHERE parent_id = ANY($1) AND NOT id = ANY($1) ORDER BY id`, ids)
	if err != nil {
		return err
	}
	// entry_terms and entry_draft_terms lose the rows by cascade, so an
	// approval of each entry's old term set must stop counting, as for a merge.
	if _, err := tx.Exec(ctx, `UPDATE entries SET terms_version = terms_version + 1
		WHERE id IN (SELECT entry_id FROM entry_terms WHERE term_id = ANY($1)
			UNION SELECT entry_id FROM entry_draft_terms WHERE term_id = ANY($1))`, ids); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM terms WHERE id = ANY($1)`, ids); err != nil {
		return err
	}
	sortUUIDs(ids)
	for _, id := range ids {
		tags = append(tags, "term:"+id.String())
	}
	for _, lang := range langs {
		tags = append(tags, "list:post:"+lang)
	}
	tags = append(tags, "redirects")
	summary := fmt.Sprintf("Deleted %d terms", len(deleted))
	if len(deleted) == 1 {
		summary = fmt.Sprintf("Deleted term '%s'", deleted[0].Name)
	}
	if err := s.notify.PublicContentChangedTx(ctx, tx, tags, deploy.ChangeFor(ctx, summary)); err != nil {
		return fmt.Errorf("queue publish: %w", err)
	}
	return nil
}

// recordDeleteTx redirects term's archive address, its page/1/ alias and each
// later page its published entries fill to redirects.DeletedTermTarget. Every
// page goes to the first page there, because the later ones list other entries.
// A term without an archive gets no redirect.
func (s *Store) recordDeleteTx(ctx context.Context, tx pgx.Tx, langs []redirects.Language, term Term, manageRedirects bool) error {
	ref := redirects.TermRef{Taxonomy: term.Taxonomy, Slug: term.Slug, Lang: term.Lang}
	source := redirects.TermPathForModel(ref, langs, s.model)
	if source == "" {
		return nil
	}
	pages, err := s.archivePagesTx(ctx, tx, term)
	if err != nil {
		return err
	}
	target := redirects.DeletedTermTarget(ref, langs, s.model)
	sources := []string{source, source + "page/1/"}
	for page := int64(2); page <= pages; page++ {
		sources = append(sources, source+fmt.Sprintf("page/%d/", page))
	}
	for _, from := range sources {
		if _, err := redirects.RecordTermDeleteTx(ctx, tx, term.ID, from, target, manageRedirects); err != nil {
			return fmt.Errorf("record term redirect: %w", err)
		}
	}
	return nil
}

// BulkTranslate creates a term in lang for each listed term whose translation
// group has none yet, copying its taxonomy, slug, name, description and SEO
// into the same translation group. The translation in lang of each listed
// term, created or existing, gets the parent's translation in lang as its
// parent when one exists and it has no parent yet. It returns only the terms
// it created. Errors are a
// ValidationError for an unknown id or language and ErrConflict when the slug
// is taken in lang.
func (s *Store) BulkTranslate(ctx context.Context, ids []uuid.UUID, lang string) ([]Term, error) {
	ids, err := validateBulkIDs(ids)
	if err != nil {
		return nil, err
	}
	if lang == "" {
		return nil, ValidationError{Msg: "lang is required", Field: "lang"}
	}
	return db.InTx(ctx, s.pool, func(tx pgx.Tx) ([]Term, error) {
		if err := redirects.LockAddressesTx(ctx, tx); err != nil {
			return nil, err
		}
		sources, err := s.collect(tx.Query(ctx, `SELECT `+cols+` FROM terms
			WHERE id = ANY($1) AND taxonomy = ANY($2) ORDER BY created_at, id FOR SHARE`, ids, s.TaxonomyKeys()))
		if err != nil {
			return nil, err
		}
		if len(sources) != len(ids) {
			return nil, ValidationError{Msg: "unknown term id", Field: "term_ids"}
		}
		created := []Term{}
		var tags []string
		for _, src := range sources {
			if err := lockGroupTx(ctx, tx, src.TranslationGroup); err != nil {
				return nil, err
			}
			var exists bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM terms
				WHERE translation_group = $1 AND lang = $2)`, src.TranslationGroup, lang).Scan(&exists); err != nil {
				return nil, err
			}
			if exists {
				continue
			}
			if err := checkSEOSize(src.SEO); err != nil {
				return nil, err
			}
			id, err := db.NewID()
			if err != nil {
				return nil, err
			}
			term, err := s.scan(tx.QueryRow(ctx, `INSERT INTO terms
				(id, taxonomy, lang, slug, name, description, seo, translation_group)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8) RETURNING `+cols,
				id, src.Taxonomy, lang, src.Slug, src.Name, src.Description, src.SEO, src.TranslationGroup))
			if err != nil {
				return nil, mapErr(err)
			}
			siblings, err := termTagsTx(ctx, tx, `SELECT id FROM terms
				WHERE translation_group = $1 AND id <> $2 ORDER BY id`, term.TranslationGroup, term.ID)
			if err != nil {
				return nil, err
			}
			tags = append(tags, siblings...)
			created = append(created, term)
		}
		// Parents are mapped after every insert, so a parent translated in the
		// same call is found whatever the order of term_ids. A translation that
		// existed before the call gets a parent only when it has none, and never
		// one that descends from it.
		reparented := map[uuid.UUID]bool{}
		for _, src := range sources {
			if src.ParentID == nil {
				continue
			}
			var id uuid.UUID
			err := tx.QueryRow(ctx, `WITH RECURSIVE target AS (
					SELECT p2.id FROM terms p
					JOIN terms p2 ON p2.translation_group = p.translation_group AND p2.lang = $3
					WHERE p.id = $2
				), ancestors AS (
					SELECT t.id, t.parent_id, ARRAY[t.id] AS path FROM terms t JOIN target ON t.id = target.id
					UNION ALL
					SELECT t.id, t.parent_id, array_append(a.path, t.id)
					FROM terms t JOIN ancestors a ON t.id = a.parent_id
					WHERE t.id <> ALL (a.path)
				)
				UPDATE terms c SET parent_id = target.id, updated_at = now()
				FROM target
				WHERE c.translation_group = $1 AND c.lang = $3 AND c.parent_id IS NULL
				AND NOT EXISTS (SELECT 1 FROM ancestors WHERE ancestors.id = c.id)
				RETURNING c.id`, src.TranslationGroup, *src.ParentID, lang).Scan(&id)
			if errors.Is(err, pgx.ErrNoRows) {
				continue
			}
			if err != nil {
				return nil, err
			}
			reparented[id] = true
		}
		for i, term := range created {
			if reparented[term.ID] {
				if created[i], err = s.scan(tx.QueryRow(ctx, `SELECT `+cols+` FROM terms WHERE id = $1`, term.ID)); err != nil {
					return nil, err
				}
				delete(reparented, term.ID)
			}
		}
		for id := range reparented {
			tags = append(tags, "term:"+id.String())
		}
		if len(tags) == 0 {
			return created, nil
		}
		slices.Sort(tags)
		tags = slices.Compact(tags)
		if len(created) > 0 {
			tags = append(tags, "list:post:"+lang)
		}
		summary := fmt.Sprintf("Translated %d terms into %s", len(sources), lang)
		if len(sources) == 1 {
			summary = fmt.Sprintf("Translated term '%s' into %s", sources[0].Name, lang)
		}
		if err := s.notify.PublicContentChangedTx(ctx, tx, tags, deploy.ChangeFor(ctx, summary)); err != nil {
			return nil, fmt.Errorf("queue publish: %w", err)
		}
		return created, nil
	})
}
