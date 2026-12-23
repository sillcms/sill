package content

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/db"
	"gocms/api/internal/deploy"
	"gocms/api/internal/redirects"
)

// ImportEntry is one entry in a bulk import. Status defaults to draft. A
// published entry without PublishedAt receives the import time.
type ImportEntry struct {
	Input       Input
	Status      string
	PublishedAt *time.Time
	CreatedAt   *time.Time
	UpdatedAt   *time.Time
	// ScheduledBy is the user a scheduled entry publishes as. Without one the
	// entry goes back to draft when it is due.
	ScheduledBy *uuid.UUID
}

// ImportEntries creates every item in one transaction, so a failure writes no
// entries. Translation groups are taken from the input because one member of a
// group can precede the others in an export. When published entries are
// created, the deploy notifier runs once with their combined tags, and each
// one is announced to outgoing webhooks as published. An entry whose cover is
// not in this media library is imported without it; coverless lists those
// entries as type/lang/slug. Each imported translation records its group's
// source, as creating one does.
func (s *Store) ImportEntries(ctx context.Context, items []ImportEntry) (coverless []string, err error) {
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		_, dropped, err := s.ImportEntriesTx(ctx, tx, items)
		coverless = dropped
		return err
	})
	if err != nil {
		return nil, err
	}
	return coverless, nil
}

// ImportEntriesTx is ImportEntries inside the caller's transaction, returning
// the imported entries in input order. The caller owns the transaction's other
// writes, so a migration can commit its source-ID map atomically with the
// entries it describes.
func (s *Store) ImportEntriesTx(ctx context.Context, tx pgx.Tx, items []ImportEntry) ([]Entry, []string, error) {
	if err := redirects.LockAddressesTx(ctx, tx); err != nil {
		return nil, nil, err
	}
	langs, err := redirects.ActiveLanguages(ctx, tx)
	if err != nil {
		return nil, nil, err
	}
	var gated bool
	if err := tx.QueryRow(ctx, `SELECT coalesce((SELECT require_approval FROM site_settings), false)`).Scan(&gated); err != nil {
		return nil, nil, err
	}
	tags := []string{}
	published := []Entry{}
	entries := make([]Entry, 0, len(items))
	var coverless []string
	for i, item := range items {
		in := item.Input
		e, dropped, err := importEntryTx(ctx, tx, langs, item, gated)
		if err != nil {
			return nil, nil, fmt.Errorf("entry %d (%s/%s/%s): %w", i+1, in.Type, in.Lang, in.Slug, err)
		}
		entries = append(entries, e)
		if dropped {
			coverless = append(coverless, in.Type+"/"+in.Lang+"/"+in.Slug)
		}
		if e.Status == "published" {
			before := e
			before.Status = "draft"
			tags = append(tags, TagsForChange(before, e, false)...)
			published = append(published, e)
		}
	}
	ids := make([]uuid.UUID, 0, len(entries))
	for _, e := range entries {
		ids = append(ids, e.ID)
	}
	// A group's source can come after its translations, so the source each
	// imported translation starts from is recorded once all are in.
	if err := recordSourceRevisionTx(ctx, tx, ids...); err != nil {
		return nil, nil, fmt.Errorf("record translation sources: %w", err)
	}
	if len(tags) != 0 {
		summary := fmt.Sprintf("Imported %d entries", len(entries))
		if len(entries) == 1 {
			summary = fmt.Sprintf("Imported '%s'", entries[0].Title)
		}
		if err := s.notify.PublicContentChangedTx(ctx, tx, tags, deploy.ChangeFor(ctx, summary)); err != nil {
			return nil, nil, fmt.Errorf("queue publish: %w", err)
		}
	}
	if s.events != nil {
		for _, e := range published {
			if err := s.events.EntryEventTx(ctx, tx, EventPublished, e); err != nil {
				return nil, nil, fmt.Errorf("queue webhooks: %w", err)
			}
		}
	}
	return entries, coverless, nil
}

// importEntryTx reports whether it left out a cover the media library lacks.
// gated is whether the site requires approval, which refuses a published
// entry: an import cannot carry an approval.
func importEntryTx(ctx context.Context, tx pgx.Tx, langs []redirects.Language, item ImportEntry, gated bool) (Entry, bool, error) {
	in := item.Input
	if err := in.validate(); err != nil {
		return Entry{}, false, err
	}
	status := item.Status
	if status == "" {
		status = "draft"
	}
	if !ValidStatus(status) {
		return Entry{}, false, ValidationError{Msg: "status must be draft, scheduled, published, private or trash", Field: "status"}
	}
	if gated && status == "published" {
		return Entry{}, false, ValidationError{Field: "status", Msg: "the site requires approval, so a published entry cannot be imported: " +
			"import it as a draft and review it, or turn require_approval off for the import"}
	}
	if status == "scheduled" {
		if in.PublishAt == nil {
			return Entry{}, false, ValidationError{Msg: "publish_at is required when status is scheduled", Field: "publish_at"}
		}
		if !in.PublishAt.After(time.Now()) {
			return Entry{}, false, ValidationError{Msg: "publish_at must be in the future when status is scheduled", Field: "publish_at"}
		}
	}
	if redirects.EntryPathReserved(redirects.EntryRef{Type: in.Type, Slug: in.Slug, Lang: in.Lang}, langs) {
		return Entry{}, false, ValidationError{Msg: "slug would take over the blog index or a language home page", Field: "slug"}
	}
	in.fill(Entry{})
	dropped := false
	if err := checkCover(ctx, tx, in.CoverMediaID.ID); errors.Is(err, errUnknownCover) {
		in.CoverMediaID.ID = nil
		dropped = true
	} else if err != nil {
		return Entry{}, false, err
	}
	group, err := db.NewID()
	if err != nil {
		return Entry{}, false, err
	}
	if in.TranslationGroup != nil {
		group = *in.TranslationGroup
	}
	id, err := db.NewID()
	if err != nil {
		return Entry{}, false, err
	}
	e, err := ScanEntry(tx.QueryRow(ctx, `INSERT INTO entries
		(id, type, slug, lang, translation_group, status, title, body, seo, published_at, publish_at, cover_media_id, excerpt, author_id, created_at, updated_at, scheduled_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9,
			coalesce($10::timestamptz, CASE WHEN $6 = 'published' THEN now() ELSE NULL END), $11, $12, $13, $14,
			coalesce($15, now()), coalesce($16, now()), CASE WHEN $6 = 'scheduled' THEN $17::uuid END)
		RETURNING `+EntryCols,
		id, in.Type, in.Slug, in.Lang, group, status, in.Title, in.Body, in.SEO, item.PublishedAt, in.PublishAt,
		in.CoverMediaID.ID, *in.Excerpt, in.AuthorID, item.CreatedAt, item.UpdatedAt, item.ScheduledBy))
	return e, dropped, mapErr(err)
}
