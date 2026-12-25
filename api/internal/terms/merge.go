package terms

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/db"
	"gocms/api/internal/deploy"
	"gocms/api/internal/model"
	"gocms/api/internal/redirects"
)

// Redirect is a redirect a term write recorded from a term's old archive address.
type Redirect struct {
	SourcePath string `json:"source_path"`
	Target     string `json:"target"`
}

// MergeResult reports what Merge changed. EntriesMoved leaves out entries whose
// type the taxonomy does not cover, though their stored assignment moves too.
// Redirect is nil when no redirect was recorded, because the taxonomy has no
// archives or another redirect already owns the merged term's address.
type MergeResult struct {
	Term         Term      `json:"term"`
	EntriesMoved int64     `json:"entries_moved"`
	Redirect     *Redirect `json:"redirect"`
}

// Merge folds the term id into the kept term intoID and deletes id. Entries
// tagged with id are tagged with the kept term instead, id's archive address
// redirects to the kept term's, id's translations join the kept term's
// translation group in every language it has no term for yet, and id's child
// terms take id's parent. Both terms must share taxonomy and language.
// It returns ErrNotFound when id does not exist and a ValidationError when
// intoID cannot take it; manageRedirects is as for Update.
func (s *Store) Merge(ctx context.Context, id, intoID uuid.UUID, manageRedirects bool) (MergeResult, error) {
	if id == intoID {
		return MergeResult{}, ValidationError{Msg: "a term cannot be merged into itself", Field: "into_id"}
	}
	var result MergeResult
	err := retryTaggedLate(func() (err error) {
		result, err = s.merge(ctx, id, intoID, manageRedirects)
		return err
	})
	return result, err
}

func (s *Store) merge(ctx context.Context, id, intoID uuid.UUID, manageRedirects bool) (MergeResult, error) {
	return db.InTx(ctx, s.pool, func(tx pgx.Tx) (MergeResult, error) {
		if err := redirects.LockAddressesTx(ctx, tx); err != nil {
			return MergeResult{}, err
		}
		if err := lockTaggedEntriesTx(ctx, tx, []uuid.UUID{id}); err != nil {
			return MergeResult{}, err
		}
		// The merge also changes the merged term's children and both terms'
		// translations. It locks them all here, before the redirects.
		locked, err := s.collect(tx.Query(ctx, `SELECT `+cols+` FROM terms
			WHERE taxonomy = ANY($2) AND (id = ANY($1) OR parent_id = $3
				OR translation_group IN (SELECT translation_group FROM terms WHERE id = ANY($1)))
			ORDER BY id FOR UPDATE`, []uuid.UUID{id, intoID}, s.TaxonomyKeys(), id))
		if err != nil {
			return MergeResult{}, err
		}
		if err := lockLateChildrenTx(ctx, tx, []uuid.UUID{id}); err != nil {
			return MergeResult{}, err
		}
		if err := lockLateEntriesTx(ctx, tx, []uuid.UUID{id}); err != nil {
			return MergeResult{}, err
		}
		var merged, kept *Term
		for i := range locked {
			switch locked[i].ID {
			case id:
				merged = &locked[i]
			case intoID:
				kept = &locked[i]
			}
		}
		switch {
		case merged == nil:
			return MergeResult{}, ErrNotFound
		case kept == nil:
			return MergeResult{}, ValidationError{Msg: "into_id does not exist", Field: "into_id"}
		case merged.Taxonomy != kept.Taxonomy || merged.Lang != kept.Lang:
			return MergeResult{}, ValidationError{Msg: "terms must use the same taxonomy and language", Field: "into_id"}
		}

		groups := []uuid.UUID{merged.TranslationGroup, kept.TranslationGroup}
		slices.SortFunc(groups, func(a, b uuid.UUID) int { return bytes.Compare(a[:], b[:]) })
		for _, group := range groups {
			if err := lockGroupTx(ctx, tx, group); err != nil {
				return MergeResult{}, err
			}
		}
		// Both groups' archives change their hreflang alternates, and children
		// change parent; the merged term's tag also covers the entry pages
		// that showed it.
		tags, err := termTagsTx(ctx, tx, `SELECT id FROM terms
			WHERE translation_group = ANY($1) OR parent_id = $2 ORDER BY id`, groups, id)
		if err != nil {
			return MergeResult{}, err
		}

		if err := redirects.LockTx(ctx, tx); err != nil {
			return MergeResult{}, err
		}
		if _, err := tx.Exec(ctx, `UPDATE redirects SET term_id = $2 WHERE term_id = $1`, id, intoID); err != nil {
			return MergeResult{}, err
		}
		// Runs before the entries move, while the merged term's page count is known.
		redirect, err := s.recordMoveTx(ctx, tx, intoID, *merged, *kept, manageRedirects)
		if err != nil {
			return MergeResult{}, err
		}
		var moved int64
		// Working drafts' term sets move too, or deleting the merged term
		// would drop it from them by cascade.
		if err := tx.QueryRow(ctx, `WITH moved AS (
				DELETE FROM entry_terms WHERE term_id = $1 RETURNING entry_id
			), added AS (
				INSERT INTO entry_terms (entry_id, term_id)
				SELECT entry_id, $2 FROM moved ON CONFLICT DO NOTHING
			), draft_moved AS (
				DELETE FROM entry_draft_terms WHERE term_id = $1 RETURNING entry_id
			), draft_added AS (
				INSERT INTO entry_draft_terms (entry_id, term_id)
				SELECT entry_id, $2 FROM draft_moved ON CONFLICT DO NOTHING
			), bumped AS (
				UPDATE entries SET terms_version = terms_version + 1
				WHERE id IN (SELECT entry_id FROM moved UNION SELECT entry_id FROM draft_moved)
			) SELECT count(*) FROM moved JOIN entries e ON e.id = moved.entry_id
				WHERE `+model.TermCounts("$3::text", "e.type", "$4"), id, intoID, kept.Taxonomy, s.model.TaxonomyTypes()).Scan(&moved); err != nil {
			return MergeResult{}, err
		}
		if _, err := tx.Exec(ctx, `UPDATE terms SET translation_group = $1, updated_at = now()
			WHERE translation_group = $2 AND id <> $3
			AND lang NOT IN (SELECT lang FROM terms WHERE translation_group = $1)`,
			kept.TranslationGroup, merged.TranslationGroup, id); err != nil {
			return MergeResult{}, err
		}
		// Taking the merged term's parent cannot create a cycle, which moving
		// children under the kept term could when it sits below the merged term.
		if _, err := tx.Exec(ctx, `UPDATE terms SET parent_id = $2, updated_at = now()
			WHERE parent_id = $1`, id, merged.ParentID); err != nil {
			return MergeResult{}, err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM terms WHERE id = $1`, id); err != nil {
			return MergeResult{}, err
		}
		tags = append(tags, "list:post:"+kept.Lang, "redirects")
		if err := s.notify.PublicContentChangedTx(ctx, tx, tags,
			deploy.ChangeFor(ctx, fmt.Sprintf("Merged term '%s' into '%s'", merged.Name, kept.Name))); err != nil {
			return MergeResult{}, fmt.Errorf("queue publish: %w", err)
		}
		after, err := s.scan(tx.QueryRow(ctx, `SELECT `+cols+` FROM terms WHERE id = $1`, intoID))
		if err != nil {
			return MergeResult{}, err
		}
		return MergeResult{Term: after, EntriesMoved: moved, Redirect: redirect}, nil
	})
}

// lockTaggedEntriesTx locks the entries tagged with ids, on the entry or on its
// working draft. Removing a term changes them, so they come before the terms, in
// the order db.InTx gives.
func lockTaggedEntriesTx(ctx context.Context, tx pgx.Tx, ids []uuid.UUID) error {
	_, err := tx.Exec(ctx, taggedEntriesSQL, ids)
	return err
}

const taggedEntriesSQL = `SELECT 1 FROM entries WHERE id IN (SELECT entry_id FROM entry_terms WHERE term_id = ANY($1)
	UNION SELECT entry_id FROM entry_draft_terms WHERE term_id = ANY($1)) ORDER BY id FOR NO KEY UPDATE`

var errTaggedLate = errors.New("another write holds an entry or child term that just got the term")

// lockLateEntriesTx locks the entries that got one of ids after
// lockTaggedEntriesTx read them. The caller holds those terms, so no entry can
// get one from here on. The write that holds such an entry may next wait for a
// lock the caller has, so this does not wait for it and returns errTaggedLate.
func lockLateEntriesTx(ctx context.Context, tx pgx.Tx, ids []uuid.UUID) error {
	_, err := tx.Exec(ctx, taggedEntriesSQL+` NOWAIT`, ids)
	if db.IsLockTimeout(err) {
		return errTaggedLate
	}
	return err
}

// lockLateChildrenTx locks the terms that became children of ids after the
// caller's lock query began, which that query does not return. The caller holds
// ids, so no term can become their child from here on. It does not wait, as
// lockLateEntriesTx does not.
func lockLateChildrenTx(ctx context.Context, tx pgx.Tx, ids []uuid.UUID) error {
	_, err := tx.Exec(ctx, `SELECT 1 FROM terms WHERE parent_id = ANY($1) ORDER BY id FOR UPDATE NOWAIT`, ids)
	if db.IsLockTimeout(err) {
		return errTaggedLate
	}
	return err
}

// retryTaggedLate runs write, a whole transaction, again while it ends with
// errTaggedLate. The next run waits for that row before it goes on.
// Nothing a write does outlives its rolled back transaction.
func retryTaggedLate(write func() error) error {
	for try := 1; ; try++ {
		if err := write(); try == 5 || !errors.Is(err, errTaggedLate) {
			return err
		}
	}
}

// lockWithChildrenTx locks ids and their child terms, which deleting them
// changes, so that a delete holds no redirects while it waits for a child.
func lockWithChildrenTx(ctx context.Context, tx pgx.Tx, ids []uuid.UUID) error {
	if _, err := tx.Exec(ctx, `SELECT 1 FROM terms WHERE id = ANY($1) OR parent_id = ANY($1) ORDER BY id FOR UPDATE`, ids); err != nil {
		return err
	}
	return lockLateChildrenTx(ctx, tx, ids)
}

// recordMoveTx records redirects from from's archive address to to's, owned by
// owner: one for the first page, one for its page/1/ alias, and one for each
// later page from's published entries fill now. When from has no archive it only
// frees to's address. It returns the first-page redirect, or nil when none was
// recorded, as when either term has no archive. The target has at least as many
// pages: a rename keeps the entries and a merge adds them to the kept term.
func (s *Store) recordMoveTx(ctx context.Context, tx pgx.Tx, owner uuid.UUID, from, to Term, manageRedirects bool) (*Redirect, error) {
	langs, err := redirects.AllLanguages(ctx, tx)
	if err != nil {
		return nil, err
	}
	source := redirects.TermPathForModel(redirects.TermRef{Taxonomy: from.Taxonomy, Slug: from.Slug, Lang: from.Lang}, langs, s.model)
	target := redirects.TermPathForModel(redirects.TermRef{Taxonomy: to.Taxonomy, Slug: to.Slug, Lang: to.Lang}, langs, s.model)
	if target == "" {
		return nil, nil
	}
	if source == "" {
		if err := redirects.RecordTermArrivalTx(ctx, tx, owner, target, manageRedirects); err != nil {
			return nil, fmt.Errorf("free term address: %w", err)
		}
		return nil, nil
	}
	pages, err := s.archivePagesTx(ctx, tx, from)
	if err != nil {
		return nil, err
	}
	recorded, err := redirects.RecordTermMoveTx(ctx, tx, owner, source, target, pages, manageRedirects)
	if err != nil {
		return nil, fmt.Errorf("record term redirect: %w", err)
	}
	if !recorded {
		return nil, nil
	}
	return &Redirect{SourcePath: source, Target: target}, nil
}

// archivePagesTx returns how many pages term's archive has now.
func (s *Store) archivePagesTx(ctx context.Context, tx pgx.Tx, term Term) (int64, error) {
	var published int64
	if err := tx.QueryRow(ctx, `SELECT count(e.id)::bigint
		FROM entry_terms et
		JOIN entries e ON e.id = et.entry_id AND e.status = 'published' AND e.lang = $2
			AND `+model.TermCounts("$3::text", "e.type", "$4")+`
		WHERE et.term_id = $1`, term.ID, term.Lang, term.Taxonomy, s.model.TaxonomyTypes()).Scan(&published); err != nil {
		return 0, err
	}
	return redirects.ArchivePages(published), nil
}
