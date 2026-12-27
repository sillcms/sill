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
	// SourceID is the entry's id where it was exported, so that a reference
	// to it from another item follows it to its new id. No two items may have
	// the same one.
	SourceID uuid.UUID
}

// ImportEntries creates every item in one transaction, so a failure writes no
// entries. Translation groups are taken from the input because one member of a
// group can precede the others in an export. When published entries are
// created, the deploy notifier runs once with their combined tags, and each
// one is announced to outgoing webhooks as published. An entry whose cover is
// not in this media library is imported without it, and dropped lists it as
// type/lang/slug. An optional custom field that names a file or entry this site
// does not have loses that link, and dropped lists it as type/lang/slug
// fields.key. Custom fields pass the checks of a save apart from the link
// length, so a translation whose shared values are not its source's is refused.
// Each imported translation records its group's source, as creating one does.
func (s *Store) ImportEntries(ctx context.Context, items []ImportEntry) (dropped []string, err error) {
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var err error
		_, dropped, err = s.ImportEntriesTx(ctx, tx, items)
		return err
	})
	if err != nil {
		return nil, err
	}
	return dropped, nil
}

// ImportEntriesTx is ImportEntries inside the caller's transaction, returning
// the imported entries in input order. The caller owns the transaction's other
// writes, so a migration can commit its source-ID map atomically with the
// entries it describes.
func (s *Store) ImportEntriesTx(ctx context.Context, tx pgx.Tx, items []ImportEntry) ([]Entry, []string, error) {
	if err := redirects.LockAddressesTx(ctx, tx); err != nil {
		return nil, nil, err
	}
	// Creating an entry locks the files it names, so the entries come first.
	if err := LockImportGroupsTx(ctx, tx, items); err != nil {
		return nil, nil, err
	}
	langs, err := redirects.AllLanguages(ctx, tx)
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
	var dropped []string
	imported := make(map[uuid.UUID]importedEntry, len(items))
	ids := make([]uuid.UUID, len(items))
	groups := make([]uuid.UUID, len(items))
	for i, item := range items {
		if ids[i], err = db.NewID(); err != nil {
			return nil, nil, err
		}
		if groups[i], err = db.NewID(); err != nil {
			return nil, nil, err
		}
		if item.Input.TranslationGroup != nil {
			groups[i] = *item.Input.TranslationGroup
		}
		if item.SourceID != uuid.Nil {
			// A reference to a repeated id could mean either entry.
			if first, repeated := imported[item.SourceID]; repeated {
				in := item.Input
				return nil, nil, fmt.Errorf("entry %d (%s/%s/%s): %w", i+1, in.Type, in.Lang, in.Slug,
					ValidationError{Msg: fmt.Sprintf("the id is already used by entry %d of this import", first.item+1), Field: "id"})
			}
			imported[item.SourceID] = importedEntry{id: ids[i], typ: item.Input.Type, item: i}
		}
	}
	prepared := make([]ImportEntry, len(items))
	copy(prepared, items)
	for i, item := range prepared {
		in := item.Input
		if err := s.validate(&in, nil); err != nil {
			return nil, nil, fmt.Errorf("entry %d (%s/%s/%s): %w", i+1, in.Type, in.Lang, in.Slug, err)
		}
		prepared[i].Input = in
	}
	if err := lockImportAddressesTx(ctx, tx, prepared, groups); err != nil {
		return nil, nil, err
	}
	for i, item := range prepared {
		in := item.Input
		e, lost, err := s.importEntryTx(ctx, tx, langs, ids[i], groups[i], item, imported, gated)
		if err != nil {
			return nil, nil, fmt.Errorf("entry %d (%s/%s/%s): %w", i+1, in.Type, in.Lang, in.Slug, err)
		}
		entries = append(entries, e)
		for _, what := range lost {
			dropped = append(dropped, in.Type+"/"+in.Lang+"/"+in.Slug+what)
		}
	}
	// An entry the site had is the source of its group, so it may not change
	// until the imported ones have its shared values. A group can have got one
	// since the lock above.
	if err := lockTranslationsTx(ctx, tx, ids...); err != nil {
		return nil, nil, err
	}
	for i, e := range entries {
		if e, err = s.finishImportTx(ctx, tx, e, ids); err != nil {
			return nil, nil, fmt.Errorf("entry %d (%s/%s/%s): %w", i+1, entries[i].Type, entries[i].Lang, entries[i].Slug, err)
		}
		entries[i] = e
		if e.Status == "published" {
			before := e
			before.Status = "draft"
			tags = append(tags, TagsForChange(before, e, false)...)
			published = append(published, e)
		}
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
	return entries, dropped, nil
}

// maxImportAddressLocks is the most entries an import locks the addresses of. It
// holds two locks for each until it commits, and PostgreSQL has room for about
// 6,400 in all with its default settings.
const maxImportAddressLocks = 1000

// lockImportAddressesTx locks every address an import takes, in key order,
// before the first insert checks its own. One batch keeps two multi-entry
// writes from taking the same keys in opposite orders. A larger import goes
// without: it still refuses an address that is reserved, but not one that is
// being reserved at the same moment.
func lockImportAddressesTx(ctx context.Context, tx pgx.Tx, items []ImportEntry, groups []uuid.UUID) error {
	if len(items) == 0 || len(items) > maxImportAddressLocks {
		return nil
	}
	types := make([]string, len(items))
	langs := make([]string, len(items))
	slugs := make([]string, len(items))
	for i, item := range items {
		types[i], langs[i], slugs[i] = item.Input.Type, item.Input.Lang, item.Input.Slug
	}
	_, err := tx.Exec(ctx, `WITH addresses AS (SELECT * FROM unnest($1::text[], $2::text[], $3::text[], $4::uuid[]) a (type, lang, slug, translation_group)) `+
		lockAddressesSQL, types, langs, slugs, groups)
	return err
}

// LockImportGroupsTx locks the entries the site already has in the translation
// groups that items join, by id. A caller whose transaction locks media before
// ImportEntriesTx calls it ahead of that, in the order db.InTx gives.
func LockImportGroupsTx(ctx context.Context, tx pgx.Tx, items []ImportEntry) error {
	var groups []uuid.UUID
	for _, item := range items {
		if group := item.Input.TranslationGroup; group != nil {
			groups = append(groups, *group)
		}
	}
	return lockGroupsTx(ctx, tx, groups...)
}

// ImportedLinksTx returns in with the cover, files and entry references an
// import would store: one this site lacks is left out, as ImportEntries does.
// files and entries name what the caller's import still creates; entries maps
// an entry's SourceID to its type.
func (s *Store) ImportedLinksTx(ctx context.Context, tx pgx.Tx, in Input, files map[uuid.UUID]bool, entries map[uuid.UUID]string) (Input, error) {
	if id := in.CoverMediaID.ID; id != nil && !files[*id] {
		if err := checkCover(ctx, tx, id); errors.Is(err, errUnknownCover) {
			in.CoverMediaID.ID = nil
		} else if err != nil {
			return Input{}, err
		}
	}
	imported := make(map[uuid.UUID]importedEntry, len(entries))
	for id, typ := range entries {
		imported[id] = importedEntry{id: id, typ: typ}
	}
	_, err := s.importLinksTx(ctx, tx, &in, imported, files)
	return in, err
}

// importEntryTx creates item with this id, its custom fields still to pass
// finishImportTx, and names what it left out because this site lacks it: ""
// for the cover and " fields.key" for a custom field. gated is whether the site
// requires approval, which refuses a published entry: an import cannot carry an
// approval.
func (s *Store) importEntryTx(ctx context.Context, tx pgx.Tx, langs []redirects.Language, id, group uuid.UUID, item ImportEntry,
	imported map[uuid.UUID]importedEntry, gated bool) (Entry, []string, error) {
	in := item.Input
	status := item.Status
	if status == "" {
		status = "draft"
	}
	if !ValidStatus(status) {
		return Entry{}, nil, ValidationError{Msg: "status must be draft, scheduled, published, private or trash", Field: "status"}
	}
	if gated && status == "published" {
		return Entry{}, nil, ValidationError{Field: "status", Msg: "the site requires approval, so a published entry cannot be imported: " +
			"import it as a draft and review it, or turn require_approval off for the import"}
	}
	if status == "scheduled" {
		if in.PublishAt == nil {
			return Entry{}, nil, ValidationError{Msg: "publish_at is required when status is scheduled", Field: "publish_at"}
		}
		if !in.PublishAt.After(time.Now()) {
			return Entry{}, nil, ValidationError{Msg: "publish_at must be in the future when status is scheduled", Field: "publish_at"}
		}
	}
	if redirects.EntryPathReservedForModel(redirects.EntryRef{Type: in.Type, Slug: in.Slug, Lang: in.Lang}, langs, s.model) {
		return Entry{}, nil, errReservedPath
	}
	in.fill(Entry{})
	var dropped []string
	if err := checkCover(ctx, tx, in.CoverMediaID.ID); errors.Is(err, errUnknownCover) {
		in.CoverMediaID.ID = nil
		dropped = append(dropped, "")
	} else if err != nil {
		return Entry{}, nil, err
	}
	lost, err := s.importLinksTx(ctx, tx, &in, imported, nil)
	if err != nil {
		return Entry{}, nil, err
	}
	for _, key := range lost {
		dropped = append(dropped, " fields."+key)
	}
	reserved, err := addressReservationTx(ctx, tx, id, group, in)
	if err != nil {
		return Entry{}, nil, err
	}
	if reserved != nil {
		return Entry{}, nil, ErrAddressReserved
	}
	fields := in.Fields
	if in.FocusKeyword != nil {
		if fields, err = withFocusKeyword(in.Fields, *in.FocusKeyword); err != nil {
			return Entry{}, nil, err
		}
	}
	e, err := ScanEntry(tx.QueryRow(ctx, `INSERT INTO entries
		(id, type, slug, lang, translation_group, status, title, body, seo, published_at, publish_at, cover_media_id, excerpt, comments_closed, author_id, created_at, updated_at, scheduled_by, fields)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9,
			coalesce($10::timestamptz, CASE WHEN $6 = 'published' THEN now() ELSE NULL END), $11, $12, $13, $14, $15,
			coalesce($16, now()), coalesce($17, now()), CASE WHEN $6 = 'scheduled' THEN $18::uuid END, $19)
		RETURNING `+EntryCols,
		id, in.Type, in.Slug, in.Lang, group, status, in.Title, in.Body, in.SEO, item.PublishedAt, in.PublishAt,
		in.CoverMediaID.ID, *in.Excerpt, *in.CommentsClosed, in.AuthorID, item.CreatedAt, item.UpdatedAt, item.ScheduledBy, fields))
	return e, dropped, mapErr(err)
}
