// Package terms stores categories, tags and the terms of declared taxonomies,
// and which entries have them.
package terms

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/adminevents"
	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/db"
	"gocms/api/internal/deploy"
	"gocms/api/internal/model"
	"gocms/api/internal/redirects"
	"gocms/api/internal/slug"
)

var (
	ErrNotFound = db.NotFound("not found")
	ErrConflict = db.Conflict("a term with this taxonomy, language and slug already exists")

	errGroupConflict = conflictError("the translation group already has a term in this language")

	// ErrStaleTerms refuses a write to an entry's terms based on a version
	// that is no longer current.
	ErrStaleTerms = conflictError("the entry's terms changed since they were read; reload them and try again")
)

// conflictError is an ErrConflict with its own message for API callers.
type conflictError string

func (e conflictError) Error() string { return string(e) }
func (conflictError) Unwrap() error   { return ErrConflict }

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

type Term struct {
	ID               uuid.UUID       `json:"id"`
	Taxonomy         string          `json:"taxonomy"`
	Lang             string          `json:"lang"`
	Slug             string          `json:"slug"`
	Name             string          `json:"name"`
	Description      string          `json:"description"`
	SEO              json.RawMessage `json:"seo"`
	TranslationGroup uuid.UUID       `json:"translation_group"`
	ParentID         *uuid.UUID      `json:"parent_id,omitempty"`
	CreatedAt        time.Time       `json:"created_at"`
	UpdatedAt        time.Time       `json:"updated_at"`
}

// SearchAppearance says which search fields a term sets itself; a title or
// description it leaves blank falls back to the site's archive templates.
// Noindex is true when the term's own seo.robots contains "noindex" in any
// case; the taxonomy's default is not included.
type SearchAppearance struct {
	OwnTitle       bool `json:"own_title"`
	OwnDescription bool `json:"own_description"`
	Noindex        bool `json:"noindex"`
}

// TermDetail is the term shape of the admin get, create and update responses.
type TermDetail struct {
	Term
	SearchAppearance SearchAppearance `json:"search_appearance"`
}

// ForAdmin adds the term's search appearance.
func ForAdmin(t Term) TermDetail {
	return TermDetail{Term: t, SearchAppearance: searchAppearance(t.SEO)}
}

// searchAppearance treats a field that is not a string, such as a robots value
// saved before robots was validated, as unset.
func searchAppearance(raw json.RawMessage) SearchAppearance {
	var seo map[string]any
	_ = json.Unmarshal(raw, &seo)
	text := func(key string) string {
		s, _ := seo[key].(string)
		return s
	}
	return SearchAppearance{
		OwnTitle:       strings.TrimSpace(text("title")) != "",
		OwnDescription: strings.TrimSpace(text("description")) != "",
		Noindex:        strings.Contains(strings.ToLower(text("robots")), "noindex"),
	}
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
	Taxonomy         string          `json:"taxonomy"`
	Lang             string          `json:"lang"`
	Slug             string          `json:"slug"`
	Name             string          `json:"name"`
	Description      string          `json:"description"`
	SEO              json.RawMessage `json:"seo"`
	TranslationGroup *uuid.UUID      `json:"translation_group,omitempty"`
	ParentID         *uuid.UUID      `json:"parent_id,omitempty"`
}

type Store struct {
	pool   *pgxpool.Pool
	notify deploy.PublicChangeNotifier
	model  *model.Model
}

func NewStore(pool *pgxpool.Pool, notify deploy.PublicChangeNotifier) *Store {
	return &Store{pool: pool, notify: deploy.RequireNotifier(notify), model: content.DeclaredModel()}
}

// WithModel makes the store follow the taxonomies and types of the model a test
// or the server gave its content store.
func (s *Store) WithModel(m *model.Model) *Store {
	s.model = m
	return s
}

// TaxonomyKeys lists the taxonomies the store serves. Stored terms of any other
// taxonomy do not exist for its callers.
func (s *Store) TaxonomyKeys() []string { return s.model.TaxonomyKeys() }

const cols = `id, taxonomy, lang, slug, name, description, seo, translation_group, parent_id, created_at, updated_at`
const tcols = `t.id, t.taxonomy, t.lang, t.slug, t.name, t.description, t.seo, t.translation_group, t.parent_id, t.created_at, t.updated_at`

// scan reads cols. A parent stored while the taxonomy was nested is left out
// when it no longer is.
func (s *Store) scan(row pgx.Row) (Term, error) {
	var t Term
	err := row.Scan(&t.ID, &t.Taxonomy, &t.Lang, &t.Slug, &t.Name, &t.Description,
		&t.SEO, &t.TranslationGroup, &t.ParentID, &t.CreatedAt, &t.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return t, ErrNotFound
	}
	if !s.nested(t.Taxonomy) {
		t.ParentID = nil
	}
	return t, err
}

func (s *Store) nested(taxonomy string) bool {
	t, _ := s.model.Taxonomy(taxonomy)
	return t.Nested
}

func (s *Store) collect(rows pgx.Rows, err error) ([]Term, error) {
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Term, error) { return s.scan(row) })
}

// List returns admin terms; empty taxonomy or lang means all.
func (s *Store) List(ctx context.Context, taxonomy, lang string, limit, offset int) ([]Term, error) {
	if err := s.validateTaxonomyFilter(taxonomy); err != nil {
		return nil, err
	}
	limit, offset = normalizePagination(limit, offset)
	return s.collect(s.pool.Query(ctx, `SELECT `+cols+` FROM terms
		WHERE ($1 = '' OR taxonomy = $1) AND ($2 = '' OR lang = $2) AND taxonomy = ANY($5)
		ORDER BY taxonomy, lang, name, id
		LIMIT $3 OFFSET $4`, taxonomy, lang, limit, offset, s.TaxonomyKeys()))
}

func (s *Store) Get(ctx context.Context, id uuid.UUID) (Term, error) {
	return s.scan(s.pool.QueryRow(ctx, `SELECT `+cols+` FROM terms WHERE id = $1 AND taxonomy = ANY($2)`, id, s.TaxonomyKeys()))
}

// GetPublic returns one term by its public taxonomy/language/slug identity.
func (s *Store) GetPublic(ctx context.Context, taxonomy, lang, slug string) (Term, error) {
	if _, ok := s.model.Taxonomy(taxonomy); !ok {
		return Term{}, ErrNotFound
	}
	return s.scan(s.pool.QueryRow(ctx, `SELECT `+cols+` FROM terms
		WHERE taxonomy = $1 AND lang = $2 AND slug = $3`, taxonomy, lang, slug))
}

// EntryTerms returns the full terms assigned to an entry for the admin API:
// its working draft's term set when the draft holds one. The type that decides
// which taxonomies count is the draft's too, as content.EditedTypeTx says.
func (s *Store) EntryTerms(ctx context.Context, entryID uuid.UUID) ([]Term, error) {
	return s.collect(s.pool.Query(ctx, `WITH src AS (
			SELECT coalesce(d.has_terms, false) AS draft, coalesce(d.type, e.type) AS type
			FROM entries e LEFT JOIN entry_drafts d ON d.entry_id = e.id WHERE e.id = $1
		)
		SELECT `+tcols+` FROM terms t WHERE t.id IN (
			SELECT dt.term_id FROM entry_draft_terms dt, src WHERE dt.entry_id = $1 AND src.draft
			UNION ALL
			SELECT et.term_id FROM entry_terms et, src WHERE et.entry_id = $1 AND NOT src.draft)
		AND `+model.TermCounts("t.taxonomy", "(SELECT type FROM src)", "$2")+`
		ORDER BY t.taxonomy, t.name`, entryID, s.model.TaxonomyTypes()))
}

func (s *Store) Create(ctx context.Context, in Input) (Term, error) {
	return db.InTx(ctx, s.pool, func(tx pgx.Tx) (Term, error) {
		return s.CreateTx(ctx, tx, in)
	})
}

// CreateTx is Create inside the caller's transaction, so an import can commit
// the term atomically with the source-ID map row that owns it.
func (s *Store) CreateTx(ctx context.Context, tx pgx.Tx, in Input) (Term, error) {
	if err := in.validate(s.model); err != nil {
		return Term{}, err
	}
	if err := redirects.LockAddressesTx(ctx, tx); err != nil {
		return Term{}, err
	}
	group, err := db.NewID()
	if err != nil {
		return Term{}, err
	}
	if in.TranslationGroup != nil {
		if err := validateGroupTx(ctx, tx, *in.TranslationGroup, in.Taxonomy); err != nil {
			return Term{}, err
		}
		group = *in.TranslationGroup
	}
	if err := s.validateParentTx(ctx, tx, nil, in); err != nil {
		return Term{}, err
	}
	id, err := db.NewID()
	if err != nil {
		return Term{}, err
	}
	term, err := s.scan(tx.QueryRow(ctx, `INSERT INTO terms
		(id, taxonomy, lang, slug, name, description, seo, translation_group, parent_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9) RETURNING `+cols,
		id, in.Taxonomy, in.Lang, in.Slug, in.Name, in.Description, in.SEO, group, in.ParentID))
	if err != nil {
		return Term{}, mapErr(err)
	}
	// Sitemaps carry list:post:<lang> for every language; translations'
	// archives link the new term as an hreflang alternate.
	tags, err := termTagsTx(ctx, tx, `SELECT id FROM terms
		WHERE translation_group = $1 AND id <> $2 ORDER BY id`, group, term.ID)
	if err != nil {
		return Term{}, err
	}
	tags = append(tags, "list:post:"+term.Lang)
	if err := s.notify.PublicContentChangedTx(ctx, tx, tags,
		deploy.ChangeFor(ctx, fmt.Sprintf("Created term '%s'", term.Name))); err != nil {
		return Term{}, fmt.Errorf("queue publish: %w", err)
	}
	return term, nil
}

// Update replaces a term. When its archive address changes it records a
// redirect from the old address and returns it; manageRedirects lets the
// change replace redirects the term did not create (see RecordTermMoveTx).
func (s *Store) Update(ctx context.Context, id uuid.UUID, in Input, manageRedirects bool) (Term, *Redirect, error) {
	if err := in.validate(s.model); err != nil {
		return Term{}, nil, err
	}
	var moved *Redirect
	term, err := db.InTx(ctx, s.pool, func(tx pgx.Tx) (Term, error) {
		if err := redirects.LockAddressesTx(ctx, tx); err != nil {
			return Term{}, err
		}
		before, err := s.lockedTermTx(ctx, tx, id)
		if err != nil {
			return Term{}, err
		}
		if before.Taxonomy != in.Taxonomy || before.Lang != in.Lang {
			var linked bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM entry_terms WHERE term_id = $1)
				OR EXISTS (SELECT 1 FROM entry_draft_terms WHERE term_id = $1)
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
		if err := s.validateParentTx(ctx, tx, &id, in); err != nil {
			return Term{}, err
		}
		after, err := s.scan(tx.QueryRow(ctx, `UPDATE terms SET taxonomy = $2, lang = $3, slug = $4,
			name = $5, description = $6, seo = $7, parent_id = $8, translation_group = $9, updated_at = now()
			WHERE id = $1 RETURNING `+cols,
			id, in.Taxonomy, in.Lang, in.Slug, in.Name, in.Description, in.SEO, in.ParentID, group))
		if err != nil {
			return Term{}, mapErr(err)
		}
		tags := tagsForUpdate(before, after)
		if before.Taxonomy != after.Taxonomy || before.Lang != after.Lang || before.Slug != after.Slug {
			if moved, err = s.recordMoveTx(ctx, tx, id, before, after, manageRedirects); err != nil {
				return Term{}, err
			}
			tags = append(tags, "redirects")
		}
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
		if len(tags) > 0 {
			if err := s.notify.PublicContentChangedTx(ctx, tx, tags,
				deploy.ChangeFor(ctx, fmt.Sprintf("Updated term '%s'", after.Name))); err != nil {
				return Term{}, fmt.Errorf("queue publish: %w", err)
			}
		}
		return after, nil
	})
	if err != nil {
		return Term{}, nil, err
	}
	return term, moved, nil
}

func (s *Store) lockedTermTx(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Term, error) {
	return s.scan(tx.QueryRow(ctx, `SELECT `+cols+` FROM terms WHERE id = $1 AND taxonomy = ANY($2) FOR UPDATE`, id, s.TaxonomyKeys()))
}

// Delete deletes a term and redirects its archive address, its page/1/ alias
// and each later page it has to redirects.DeletedTermTarget; manageRedirects is
// as for Update.
func (s *Store) Delete(ctx context.Context, id uuid.UUID, manageRedirects bool) (Term, error) {
	var deleted Term
	err := retryTaggedLate(func() error {
		return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
			if err := redirects.LockAddressesTx(ctx, tx); err != nil {
				return err
			}
			if err := lockTaggedEntriesTx(ctx, tx, []uuid.UUID{id}); err != nil {
				return err
			}
			if err := lockWithChildrenTx(ctx, tx, []uuid.UUID{id}); err != nil {
				return err
			}
			if err := lockLateEntriesTx(ctx, tx, []uuid.UUID{id}); err != nil {
				return err
			}
			term, err := s.lockedTermTx(ctx, tx, id)
			if err != nil {
				return err
			}
			if err := s.deleteTx(ctx, tx, []Term{term}, manageRedirects); err != nil {
				return err
			}
			deleted = term
			return nil
		})
	})
	return deleted, err
}

// TermsVersion names an entry's term set: the same ids give the same version
// in any order. Two writes based on one version cannot both apply, and a set
// that changed and changed back is the same set, so replacing it loses nothing.
func TermsVersion(ids []uuid.UUID) string {
	sorted := slices.Clone(ids)
	sortUUIDs(sorted)
	h := sha256.New()
	for _, id := range sorted {
		h.Write(id[:])
	}
	return hex.EncodeToString(h.Sum(nil)[:16])
}

// SetEntryTerms replaces an entry's term set without checking a version.
func (s *Store) SetEntryTerms(ctx context.Context, entryID uuid.UUID, termIDs []uuid.UUID) error {
	return s.SetEntryTermsFrom(ctx, entryID, termIDs, "")
}

// SetEntryTermsBy is SetEntryTermsFrom for a change made by the user editor,
// who is then counted out of deciding the entry's review. It is
// content.ErrForbidden when editor may not save the entry.
func (s *Store) SetEntryTermsBy(ctx context.Context, entryID uuid.UUID, termIDs []uuid.UUID, base string, editor *auth.User) error {
	return s.setEntryTerms(ctx, entryID, termIDs, base, editor)
}

// SetEntryTermsFrom replaces the term set EntryTerms returns. Every term must
// use the entry's language, or its working draft's when the change goes to the
// draft, and a taxonomy that covers the entry's type. Assigned terms EntryTerms
// leaves out, because their taxonomy is not declared or does not cover the type,
// stay assigned. A non-empty base is the TermsVersion the caller read; the
// write fails with ErrStaleTerms when the terms changed since. Published
// entries invalidate their own page and only the term archives whose
// membership changed, unless content.TermsInDraftTx sends the change to the
// working draft, which leaves the public site alone until the draft is
// published. A change to the set raises entries.terms_version, which puts an
// earlier approval of the entry out of date.
func (s *Store) SetEntryTermsFrom(ctx context.Context, entryID uuid.UUID, termIDs []uuid.UUID, base string) error {
	return s.setEntryTerms(ctx, entryID, termIDs, base, nil)
}

func (s *Store) setEntryTerms(ctx context.Context, entryID uuid.UUID, termIDs []uuid.UUID, base string, editor *auth.User) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		return s.setEntryTermsTx(ctx, tx, entryID, termIDs, base, editor)
	})
}

// SetEntryTermsTx replaces an entry's term set inside the caller's transaction.
// It carries no editor and no expected terms version, as an import's replace
// of the set does.
func (s *Store) SetEntryTermsTx(ctx context.Context, tx pgx.Tx, entryID uuid.UUID, termIDs []uuid.UUID) error {
	return s.setEntryTermsTx(ctx, tx, entryID, termIDs, "", nil)
}

func (s *Store) setEntryTermsTx(ctx context.Context, tx pgx.Tx, entryID uuid.UUID, termIDs []uuid.UUID, base string, editor *auth.User) error {
	var editorID *uuid.UUID
	if editor != nil {
		editorID = &editor.ID
	}
	if err := redirects.LockAddressesTx(ctx, tx); err != nil {
		return err
	}
	var entryLang, entryStatus string
	err := tx.QueryRow(ctx, `SELECT lang, status FROM entries WHERE id = $1 FOR UPDATE`, entryID).Scan(&entryLang, &entryStatus)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}

	if err := content.CheckSaveTx(ctx, tx, entryID, editor); err != nil {
		return err
	}

	inDraft, err := content.TermsInDraftTx(ctx, tx, entryID, entryStatus)
	if err != nil {
		return err
	}
	if inDraft {
		if entryLang, err = content.EditedLangTx(ctx, tx, entryID, entryLang); err != nil {
			return err
		}
	}

	typ, err := content.EditedTypeTx(ctx, tx, entryID)
	if err != nil {
		return err
	}
	covering := s.model.TypeTaxonomyKeys(typ)

	wanted := uniqueUUIDs(termIDs)
	if len(wanted) > maxEntryTerms {
		return ValidationError{Msg: fmt.Sprintf("an entry can have at most %d terms", maxEntryTerms), Field: "term_ids"}
	}
	var found, sameLang, covered int
	if err := tx.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE lang = $2), count(*) FILTER (WHERE taxonomy = ANY($4))
			FROM (SELECT lang, taxonomy FROM terms WHERE id = ANY($1) AND taxonomy = ANY($3) FOR SHARE) t`,
		wanted, entryLang, s.TaxonomyKeys(), covering).Scan(&found, &sameLang, &covered); err != nil {
		return err
	}
	if found != len(wanted) {
		return ValidationError{Msg: "unknown term id", Field: "term_ids"}
	}
	if sameLang != found {
		return ValidationError{Msg: "terms must use the entry's language", Field: "term_ids"}
	}
	if covered != found {
		return ValidationError{Msg: "terms must belong to a taxonomy of the entry's content type", Field: "term_ids"}
	}

	current, err := content.EditedTermIDsTx(ctx, tx, entryID, inDraft)
	if err != nil {
		return err
	}
	rows, err := tx.Query(ctx, `SELECT id FROM terms WHERE id = ANY($1) AND taxonomy = ANY($2)`, current, covering)
	if err != nil {
		return err
	}
	visible, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return err
	}
	existing := make(map[uuid.UUID]bool, len(visible))
	for _, id := range visible {
		existing[id] = true
	}
	hidden := slices.DeleteFunc(current, func(id uuid.UUID) bool { return existing[id] })
	// The entry row is locked above, so a second write based on the same
	// read waits here and then sees the first one's terms.
	if base != "" && base != TermsVersion(slices.Collect(maps.Keys(existing))) {
		return ErrStaleTerms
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
	if len(added)+len(removed) == 0 {
		return nil
	}
	if inDraft {
		if err := content.SaveDraftTermsTx(ctx, tx, entryID, append(wanted, hidden...), editorID); err != nil {
			return err
		}
		return countTermChangeTx(ctx, tx, entryID, editorID)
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

	if err := countTermChangeTx(ctx, tx, entryID, editorID); err != nil {
		return err
	}
	if entryStatus == "published" {
		sortUUIDs(added)
		sortUUIDs(removed)
		tags := []string{"entry:" + entryID.String()}
		for _, id := range added {
			tags = append(tags, "term:"+id.String())
		}
		for _, id := range removed {
			tags = append(tags, "term:"+id.String())
		}
		var title string
		if err := tx.QueryRow(ctx, `SELECT title FROM entries WHERE id = $1`, entryID).Scan(&title); err != nil {
			return err
		}
		change := deploy.ChangeFor(ctx, fmt.Sprintf("Changed the terms of '%s'", title))
		if change.ActorID == nil {
			change.ActorID = editorID
		}
		if err := s.notify.PublicContentChangedTx(ctx, tx, tags, change); err != nil {
			return fmt.Errorf("queue publish: %w", err)
		}
	}
	return nil
}

// countTermChangeTx raises the entry's terms_version and counts editorID, when
// set, out of deciding its review.
func countTermChangeTx(ctx context.Context, tx pgx.Tx, entryID uuid.UUID, editorID *uuid.UUID) error {
	var authorID *uuid.UUID
	var version, termsVersion int
	if err := tx.QueryRow(ctx, `UPDATE entries SET terms_version = terms_version + 1 WHERE id = $1
		RETURNING author_id, version, terms_version`, entryID).Scan(&authorID, &version, &termsVersion); err != nil {
		return err
	}
	if err := adminevents.Publish(ctx, tx, adminevents.Event{
		Type:         adminevents.TypeEntryChanged,
		ActorID:      editorID,
		EntryID:      &entryID,
		AuthorID:     authorID,
		Version:      &version,
		TermsVersion: &termsVersion,
	}); err != nil {
		return err
	}
	if editorID == nil {
		return nil
	}
	_, err := tx.Exec(ctx, `INSERT INTO entry_review_editors (entry_id, user_id) VALUES ($1, $2)
		ON CONFLICT DO NOTHING`, entryID, *editorID)
	return err
}

func tagsForUpdate(before, after Term) []string {
	changed := before.Taxonomy != after.Taxonomy || before.Lang != after.Lang || before.Slug != after.Slug ||
		before.Name != after.Name || before.Description != after.Description || !bytes.Equal(before.SEO, after.SEO) ||
		!sameUUIDPtr(before.ParentID, after.ParentID) ||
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

func (s *Store) validateParentTx(ctx context.Context, tx pgx.Tx, selfID *uuid.UUID, in Input) error {
	if in.ParentID == nil {
		return nil
	}
	if !s.nested(in.Taxonomy) {
		return ValidationError{Msg: "terms of this taxonomy cannot have a parent", Field: "parent_id"}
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

func checkSEOSize(seo json.RawMessage) error {
	if content.StoredSize(seo) > content.MaxSEOBytes {
		return ValidationError{Msg: fmt.Sprintf("seo is too large: at most %d KiB", content.MaxSEOBytes>>10), Field: "seo"}
	}
	return nil
}

func (in *Input) validate(m *model.Model) error {
	if _, ok := m.Taxonomy(in.Taxonomy); !ok {
		return errUnknownTaxonomy(m)
	}
	canonical, slugErr := slug.Canonical(in.Slug)
	if slugErr != nil {
		return ValidationError{Msg: "slug must be lowercase letters, decimal digits, combining marks and single dashes", Field: "slug"}
	}
	in.Slug = canonical
	switch {
	case in.Lang == "":
		return ValidationError{Msg: "lang is required", Field: "lang"}
	case in.Name == "" || len(in.Name) > 200:
		return ValidationError{Msg: "name is required (at most 200 characters)", Field: "name"}
	}
	if len(in.SEO) == 0 || string(in.SEO) == "null" {
		in.SEO = json.RawMessage(`{}`)
	}
	if err := checkSEOSize(in.SEO); err != nil {
		return err
	}
	var seo map[string]any
	if err := json.Unmarshal(in.SEO, &seo); err != nil {
		return ValidationError{Msg: "seo must be an object", Field: "seo"}
	}
	for _, key := range []string{"title", "description", "robots"} {
		if v, present := seo[key]; present {
			if _, ok := v.(string); !ok {
				return ValidationError{Msg: "seo." + key + " must be a string", Field: "seo"}
			}
		}
	}
	return nil
}

func (s *Store) validateTaxonomyFilter(taxonomy string) error {
	if _, ok := s.model.Taxonomy(taxonomy); !ok && taxonomy != "" {
		return errUnknownTaxonomy(s.model)
	}
	return nil
}

func errUnknownTaxonomy(m *model.Model) error {
	keys := m.TaxonomyKeys()
	last := len(keys) - 1
	return ValidationError{Msg: "taxonomy must be " + strings.Join(keys[:last], ", ") + " or " + keys[last], Field: "taxonomy"}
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
	switch {
	case db.IsUniqueViolation(err):
		if db.Constraint(err) == "terms_translation_group_lang" {
			return errGroupConflict
		}
		return ErrConflict
	case db.IsForeignKeyViolation(err):
		return ValidationError{Msg: "unknown language", Field: "lang"}
	case db.IsCheckViolation(err):
		return ValidationError{Msg: "invalid term"}
	}
	return err
}
