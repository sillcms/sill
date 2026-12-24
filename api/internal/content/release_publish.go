package content

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/auth"
	"gocms/api/internal/db"
	"gocms/api/internal/deploy"
	"gocms/api/internal/model"
	"gocms/api/internal/redirects"
)

// PinnedEntry is the content a release pinned for one entry. PinnedVersion and
// PinnedTermsVersion are the entry and terms versions at the pin; publishing
// refuses the entry after either moves.
type PinnedEntry struct {
	EntryID            uuid.UUID
	PinnedVersion      int
	PinnedTermsVersion int
	Type               string
	Slug               string
	Lang               string
	Title              string
	Body               json.RawMessage
	SEO                json.RawMessage
	CoverMediaID       *uuid.UUID
	Excerpt            string
	// Fields is the entry's StoredFields at the pin.
	Fields json.RawMessage
}

func (p PinnedEntry) input() Input {
	return Input{
		Type:         p.Type,
		Slug:         p.Slug,
		Lang:         p.Lang,
		Title:        p.Title,
		Body:         p.Body,
		SEO:          p.SEO,
		CoverMediaID: OptionalID{Set: true, ID: p.CoverMediaID},
		Excerpt:      &p.Excerpt,
		fields:       p.Fields,
	}
}

// PublishBlocker is one entry that keeps a release from publishing. Reason is
// safe to show to API callers.
type PublishBlocker struct {
	EntryID uuid.UUID
	Title   string
	Reason  string
}

// PublishConflictError refuses a release publish, naming every entry that is
// not ready or no longer matches its pin.
type PublishConflictError struct {
	Blockers []PublishBlocker
}

func (e PublishConflictError) Error() string {
	parts := make([]string, 0, len(e.Blockers))
	for _, b := range e.Blockers {
		parts = append(parts, fmt.Sprintf("%q %s", b.Title, b.Reason))
	}
	return "release cannot be published: " + strings.Join(parts, "; ")
}

// Unwrap lets the HTTP layer map the error to 409.
func (e PublishConflictError) Unwrap() error { return db.ErrConflict }

// PublishPinnedTx publishes every pinned entry in tx, or none of them. Every
// entry must still be at its pinned version, outside the trash, approved when
// the site requires approval, and a published entry must still have its
// working draft and go live with the shared custom fields it was pinned with.
// Anything else is a PublishConflictError, which leaves tx as it was. u must be
// allowed to publish every entry. Exactly one deploy is queued for the batch,
// recorded in the deploy history as one change by u that names releaseName.
func (s *Store) PublishPinnedTx(ctx context.Context, tx pgx.Tx, pinned []PinnedEntry, u *auth.User, releaseName string) error {
	pins := slices.Clone(pinned)
	slices.SortFunc(pins, func(a, b PinnedEntry) int {
		return bytes.Compare(a.EntryID[:], b.EntryID[:])
	})
	if err := redirects.LockAddressesTx(ctx, tx); err != nil {
		return err
	}
	ids := make([]uuid.UUID, len(pins))
	types := make(map[uuid.UUID]string, len(pins))
	for i, pin := range pins {
		ids[i] = pin.EntryID
		types[pin.EntryID] = pin.Type
	}
	if err := lockTranslationsTx(ctx, tx, ids...); err != nil {
		return err
	}
	before := make([]Entry, 0, len(pins))
	for _, pin := range pins {
		e, err := ScanEntry(tx.QueryRow(ctx, `SELECT `+EntryCols+` FROM entries WHERE id = $1 FOR UPDATE`, pin.EntryID))
		if err != nil {
			return err
		}
		before = append(before, e)
	}
	if u != nil {
		for _, e := range before {
			if !auth.CanPublishEntry(u, e.AuthorID) {
				return ErrForbidden
			}
		}
	}
	termsVersions, err := entryTermsVersionsTx(ctx, tx, pins)
	if err != nil {
		return err
	}
	blockers, err := s.publishBlockersTx(ctx, tx, pins, before, termsVersions, types)
	if err != nil {
		return err
	}
	if len(blockers) > 0 {
		return PublishConflictError{Blockers: blockers}
	}

	tags := []string{}
	events := []entryEvent{}
	// Pins can stand in each other's way only once they are applied, so a
	// savepoint undoes them.
	if err := pgx.BeginFunc(ctx, tx, func(tx pgx.Tx) error {
		for i, pin := range pins {
			result, err := s.publishPinnedEntryTx(ctx, tx, pin, before[i], types, u)
			if invalid, refused := errors.AsType[ValidationError](err); refused {
				return PublishConflictError{Blockers: []PublishBlocker{{EntryID: pin.EntryID, Title: before[i].Title, Reason: "cannot go live: " + invalid.Msg}}}
			}
			if err != nil {
				return fmt.Errorf("%q cannot be published: %w", pin.Title, err)
			}
			tags = append(tags, result.tags...)
			events = append(events, result.events...)
		}
		blockers, err := s.changedPinsTx(ctx, tx, pins, before)
		if err == nil && len(blockers) > 0 {
			return PublishConflictError{Blockers: blockers}
		}
		return err
	}); err != nil {
		return err
	}
	change := deploy.Change{Kind: deploy.KindPublish, Summary: fmt.Sprintf("Published release '%s'", releaseName)}
	if u != nil {
		change.ActorID = &u.ID
	}
	if err := s.notify.PublicContentChangedTx(ctx, tx, tags, change); err != nil {
		return fmt.Errorf("queue publish: %w", err)
	}
	if s.events != nil {
		for _, event := range events {
			if err := s.events.EntryEventTx(ctx, tx, event.name, event.entry); err != nil {
				return fmt.Errorf("queue webhooks: %w", err)
			}
		}
	}
	return nil
}

func entryTermsVersionsTx(ctx context.Context, tx pgx.Tx, pins []PinnedEntry) (map[uuid.UUID]int, error) {
	ids := make([]uuid.UUID, len(pins))
	for i, pin := range pins {
		ids[i] = pin.EntryID
	}
	rows, err := tx.Query(ctx, `SELECT id, terms_version FROM entries WHERE id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	versions := make(map[uuid.UUID]int, len(ids))
	for rows.Next() {
		var id uuid.UUID
		var version int
		if err := rows.Scan(&id, &version); err != nil {
			return nil, err
		}
		versions[id] = version
	}
	return versions, rows.Err()
}

func (s *Store) publishBlockersTx(ctx context.Context, tx pgx.Tx, pins []PinnedEntry, before []Entry, termsVersions map[uuid.UUID]int,
	types map[uuid.UUID]string) ([]PublishBlocker, error) {
	blockers := []PublishBlocker{}
	for i, pin := range pins {
		e := before[i]
		// Trashing moves the version, so it is checked first to name the
		// reason a person can act on.
		if e.Status == "trash" {
			blockers = append(blockers, PublishBlocker{EntryID: e.ID, Title: e.Title, Reason: "is in the trash"})
			continue
		}
		if e.Version != pin.PinnedVersion || termsVersions[e.ID] != pin.PinnedTermsVersion {
			blockers = append(blockers, PublishBlocker{EntryID: e.ID, Title: e.Title, Reason: "changed since it was pinned"})
			continue
		}
		if e.Status == "published" {
			var hasDraft bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM entry_drafts WHERE entry_id = $1)`, e.ID).Scan(&hasDraft); err != nil {
				return nil, err
			}
			if !hasDraft {
				blockers = append(blockers, PublishBlocker{EntryID: e.ID, Title: e.Title, Reason: "has no working draft"})
				continue
			}
		}
		approved, err := approvalCurrentTx(ctx, tx, e.ID)
		if err != nil {
			return nil, err
		}
		if !approved {
			blockers = append(blockers, PublishBlocker{EntryID: e.ID, Title: e.Title, Reason: "needs approval"})
		}
		if reason, err := s.unpublishableReasonTx(ctx, tx, pin, e, types); err != nil {
			return nil, err
		} else if reason != "" {
			blockers = append(blockers, PublishBlocker{EntryID: e.ID, Title: e.Title, Reason: reason})
		}
	}
	return blockers, nil
}

// changedPinsTx names each pin that a published release gave another shared
// custom field than it holds. Every language has the source's value, so one
// that differs can only be found once all pins are applied, in any order.
func (s *Store) changedPinsTx(ctx context.Context, tx pgx.Tx, pins []PinnedEntry, before []Entry) ([]PublishBlocker, error) {
	var blockers []PublishBlocker
	for i, pin := range pins {
		t, _ := s.model.Type(pin.Type)
		if len(t.Shared()) == 0 {
			continue
		}
		var stored json.RawMessage
		if err := tx.QueryRow(ctx, `SELECT fields FROM entries WHERE id = $1`, pin.EntryID).Scan(&stored); err != nil {
			return nil, err
		}
		pinned, err := model.ParseValues(pin.Fields)
		if err != nil {
			return nil, err
		}
		live, err := model.ParseValues(stored)
		if err != nil {
			return nil, err
		}
		want, got := t.Visible(pinned), t.Visible(live)
		for _, f := range t.Shared() {
			if !sameValue(want[f.Key], got[f.Key]) {
				blockers = append(blockers, PublishBlocker{EntryID: pin.EntryID, Title: before[i].Title, Reason: "cannot go live: " + f.Label +
					" is pinned with a value that would not go live, because every language has the one of the entry this one translates: " +
					"publish or change that entry first, then pin this one again"})
				break
			}
		}
	}
	return blockers, nil
}

// pinBase is where publishing pin in starts for e's custom fields. Its shared
// ones follow the source, and changedPinsTx compares them once every pin is
// applied. types holds the type each entry of the release ends up with.
func (e Entry) pinBase(in Input, types map[uuid.UUID]string) fieldsBase {
	base := e.draftBase(in)
	base.follow, base.types = true, types
	return base
}

func (s *Store) unpublishableReasonTx(ctx context.Context, tx pgx.Tx, pin PinnedEntry, before Entry, types map[uuid.UUID]string) (string, error) {
	in := pin.input()
	if err := checkReservedPathTx(ctx, tx, in); err != nil {
		var invalid ValidationError
		if errors.As(err, &invalid) {
			return invalid.Msg, nil
		}
		return "", err
	}
	var taken bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM entries WHERE id <> $1
		AND ((type = $2 AND lang = $3 AND slug = $4) OR (translation_group = $5 AND lang = $3)))`,
		before.ID, in.Type, in.Lang, in.Slug, before.TranslationGroup).Scan(&taken); err != nil {
		return "", err
	}
	if taken {
		return "conflicts with existing content", nil
	}
	if err := checkCover(ctx, tx, pin.CoverMediaID); err != nil {
		if errors.Is(err, errUnknownCover) {
			return "cover image is missing", nil
		}
		var invalid ValidationError
		if errors.As(err, &invalid) {
			return invalid.Msg, nil
		}
		return "", err
	}
	if err := s.resolveFieldsTx(ctx, tx, &in, before.pinBase(in, types)); err != nil {
		var invalid ValidationError
		if errors.As(err, &invalid) {
			return "cannot go live: " + invalid.Msg, nil
		}
		return "", err
	}
	return "", nil
}

func (s *Store) publishPinnedEntryTx(ctx context.Context, tx pgx.Tx, pin PinnedEntry, before Entry, types map[uuid.UUID]string, u *auth.User) (writeResult, error) {
	in := pin.input()
	pinned := in
	if err := s.resolveFieldsTx(ctx, tx, &in, before.pinBase(in, types)); err != nil {
		return writeResult{}, err
	}
	if before.Status == "published" {
		manageRedirects := u == nil || u.Has(auth.CapRedirectsManage)
		return s.writeLockedResultTx(ctx, tx, before, u, false, nil, manageRedirects, func(tx pgx.Tx) (Entry, error) {
			if err := applyDraftTermsTx(ctx, tx, before.ID); err != nil {
				return Entry{}, err
			}
			taken, ok, err := takeDraftTx(ctx, tx, before.ID)
			if err != nil {
				return Entry{}, err
			}
			if !ok {
				return Entry{}, ErrNoDraft
			}
			if err := s.saveRevisionTx(ctx, tx, before, in, u); err != nil {
				return Entry{}, err
			}
			e, err := s.applyTx(ctx, tx, before.ID, in)
			if err != nil {
				return Entry{}, err
			}
			// The editor kept the pin while the draft moved on: the pin goes
			// live and the newer draft stays as the working draft.
			if !sameContent(pinned, taken.in) {
				if err := restoreDraftTx(ctx, tx, before.ID, taken, u); err != nil {
					return Entry{}, err
				}
			}
			if err := recordChangeTx(ctx, tx, before.ID, u, nil); err != nil {
				return Entry{}, err
			}
			return e, recordPublisherTx(ctx, tx, before.ID, u)
		})
	}
	return s.writeLockedResultTx(ctx, tx, before, u, false, nil, false, func(tx pgx.Tx) (Entry, error) {
		text, adminText := s.fieldsText(in.Type, in.fields)
		e, err := ScanEntry(tx.QueryRow(ctx, `UPDATE entries SET type = $2, slug = $3, lang = $4, title = $5,
			body = $6, seo = $7, cover_media_id = $8, excerpt = $9, status = 'published',
			published_at = coalesce(published_at, now()), published_by = $10, version = version + 1, updated_at = now(),
			fields = $11, fields_text = $12, fields_admin_text = $13
			WHERE id = $1 RETURNING `+EntryCols,
			before.ID, in.Type, in.Slug, in.Lang, in.Title, in.Body, in.SEO, in.CoverMediaID.ID, *in.Excerpt, editorID(u), in.fields, text, adminText))
		if err != nil {
			return Entry{}, err
		}
		// The entry was edited in place after the pin, and that newer content
		// is about to be overwritten: it goes live as the pin and the newer
		// content stays as the working draft.
		current := entryInput(before)
		if !sameContent(pinned, current) {
			if err := restoreDraftTx(ctx, tx, before.ID, draft{in: current, updatedAt: before.UpdatedAt}, u); err != nil {
				return Entry{}, err
			}
		}
		if err := recordChangeTx(ctx, tx, before.ID, u, nil); err != nil {
			return Entry{}, err
		}
		return e, wentLiveTx(ctx, tx, before.ID, editorID(u))
	})
}

// entryInput is the content of e as an Input.
func entryInput(e Entry) Input {
	return Input{
		Type:         e.Type,
		Slug:         e.Slug,
		Lang:         e.Lang,
		Title:        e.Title,
		Body:         e.Body,
		SEO:          e.SEO,
		CoverMediaID: OptionalID{Set: true, ID: e.CoverMediaID},
		Excerpt:      &e.Excerpt,
		fields:       e.fields,
	}
}

// sameContent reports whether two inputs hold the same published fields.
func sameContent(a, b Input) bool {
	return a.Type == b.Type && a.Slug == b.Slug && a.Lang == b.Lang && a.Title == b.Title &&
		*a.Excerpt == *b.Excerpt && sameID(a.CoverMediaID.ID, b.CoverMediaID.ID) &&
		bytes.Equal(a.Body, b.Body) && bytes.Equal(a.SEO, b.SEO) && fieldsEqual(a.fields, b.fields)
}

// restoreDraftTx puts a draft that publishing took back as the entry's working
// draft. Its schedule is not kept: the draft is no longer the one that was
// scheduled once its base went live.
func restoreDraftTx(ctx context.Context, tx pgx.Tx, id uuid.UUID, d draft, u *auth.User) error {
	_, err := tx.Exec(ctx, `INSERT INTO entry_drafts (entry_id, type, slug, lang, title, body, seo, updated_by, cover_media_id, excerpt, updated_at, fields)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)`,
		id, d.in.Type, d.in.Slug, d.in.Lang, d.in.Title, d.in.Body, d.in.SEO, editorID(u), d.in.CoverMediaID.ID, *d.in.Excerpt, d.updatedAt, d.in.fields)
	return err
}
