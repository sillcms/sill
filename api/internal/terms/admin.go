package terms

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/content"
	"gocms/api/internal/db"
)

// AdminTerm is a term as the admin list shows it.
type AdminTerm struct {
	Term
	Position int `json:"position"`
	// EntryCount counts entries in the term's language that are not in the trash.
	EntryCount int64 `json:"entry_count"`
	// Languages lists every language of the term's translation group, the term's own included.
	Languages []string `json:"languages"`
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

const entryCount = `(SELECT count(*) FROM entry_terms et
	JOIN entries e ON e.id = et.entry_id AND e.lang = t.lang AND e.status <> 'trash'
	WHERE et.term_id = t.id)`

const adminWhere = `($1 = '' OR t.taxonomy = $1) AND ($2 = '' OR t.lang = $2)
	AND ($3 = '' OR t.name ILIKE $3 OR t.slug ILIKE $3)
	AND (NOT $4 OR ` + entryCount + ` = 0)`

// ListAdmin returns one page of terms in taxonomy, language and manual order,
// and the number of terms that match the filter across all pages.
func (s *Store) ListAdmin(ctx context.Context, f AdminFilter) ([]AdminTerm, int64, error) {
	if err := validateTaxonomyFilter(f.Taxonomy); err != nil {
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
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM terms t WHERE `+adminWhere,
		f.Taxonomy, f.Lang, pattern, f.Unused).Scan(&total); err != nil {
		return nil, 0, err
	}
	// The languages subquery deliberately spans the translation group.
	rows, err := s.pool.Query(ctx, `SELECT `+tcols+`, t.position, `+entryCount+`,
		ARRAY(SELECT g.lang FROM terms g WHERE g.translation_group = t.translation_group ORDER BY g.lang)
		FROM terms t WHERE `+adminWhere+`
		ORDER BY t.taxonomy, t.lang, t.position, t.name, t.id
		LIMIT $5 OFFSET $6`, f.Taxonomy, f.Lang, pattern, f.Unused, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (AdminTerm, error) {
		var t AdminTerm
		err := row.Scan(&t.ID, &t.Taxonomy, &t.Lang, &t.Slug, &t.Name, &t.Description, &t.SEO,
			&t.TranslationGroup, &t.ParentID, &t.CreatedAt, &t.UpdatedAt, &t.Position, &t.EntryCount, &t.Languages)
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
// keep their position. The public site does not use the position.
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
			FROM (SELECT taxonomy, lang FROM terms WHERE id = ANY($1) FOR UPDATE) t`, ids).Scan(&found, &kinds); err != nil {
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

// BulkDelete deletes every listed term in one transaction. An unknown id is a
// ValidationError and deletes nothing.
func (s *Store) BulkDelete(ctx context.Context, ids []uuid.UUID) error {
	ids, err := validateBulkIDs(ids)
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT lang FROM terms WHERE id = ANY($1) ORDER BY lang FOR UPDATE`, ids)
		if err != nil {
			return err
		}
		langs, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return err
		}
		if len(langs) != len(ids) {
			return ValidationError{Msg: "unknown term id", Field: "term_ids"}
		}
		langs = slices.Compact(langs)
		// Children lose their parent through ON DELETE SET NULL.
		tags, err := termTagsTx(ctx, tx, `SELECT id FROM terms
			WHERE parent_id = ANY($1) AND NOT id = ANY($1) ORDER BY id`, ids)
		if err != nil {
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
		if err := s.notify.PublicContentChangedTx(ctx, tx, tags); err != nil {
			return fmt.Errorf("queue publish: %w", err)
		}
		return nil
	})
}

// BulkTranslate creates a term in lang for each listed term whose translation
// group has none yet, copying its taxonomy, slug, name, description and SEO
// into the same translation group. A parent maps to the parent's translation
// in lang when one exists. It returns only the terms it created. Errors are a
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
		sources, err := collect(tx.Query(ctx, `SELECT `+cols+` FROM terms
			WHERE id = ANY($1) ORDER BY created_at, id FOR SHARE`, ids))
		if err != nil {
			return nil, err
		}
		if len(sources) != len(ids) {
			return nil, ValidationError{Msg: "unknown term id", Field: "term_ids"}
		}
		created := []Term{}
		parents := map[uuid.UUID]uuid.UUID{}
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
			term, err := scan(tx.QueryRow(ctx, `INSERT INTO terms
				(id, taxonomy, lang, slug, name, description, seo, translation_group)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8) RETURNING `+cols,
				uuid.New(), src.Taxonomy, lang, src.Slug, src.Name, src.Description, src.SEO, src.TranslationGroup))
			if err != nil {
				return nil, mapErr(err)
			}
			if src.ParentID != nil {
				parents[term.ID] = *src.ParentID
			}
			siblings, err := termTagsTx(ctx, tx, `SELECT id FROM terms
				WHERE translation_group = $1 AND id <> $2 ORDER BY id`, term.TranslationGroup, term.ID)
			if err != nil {
				return nil, err
			}
			tags = append(tags, siblings...)
			created = append(created, term)
		}
		if len(created) == 0 {
			return created, nil
		}
		// Parents are mapped after every insert, so a parent translated in the
		// same call is found whatever the order of term_ids.
		for i, term := range created {
			srcParent, ok := parents[term.ID]
			if !ok {
				continue
			}
			updated, err := scan(tx.QueryRow(ctx, `UPDATE terms SET parent_id = (SELECT p2.id
					FROM terms p JOIN terms p2 ON p2.translation_group = p.translation_group AND p2.lang = $3
					WHERE p.id = $2)
				WHERE id = $1 RETURNING `+cols, term.ID, srcParent, lang))
			if err != nil {
				return nil, err
			}
			created[i] = updated
		}
		tags = append(tags, "list:post:"+lang)
		if err := s.notify.PublicContentChangedTx(ctx, tx, tags); err != nil {
			return nil, fmt.Errorf("queue publish: %w", err)
		}
		return created, nil
	})
}
