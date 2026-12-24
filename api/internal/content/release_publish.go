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
	for i, pin := range pins {
		ids[i] = pin.EntryID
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
	ready, blockers, err := readyPinsTx(ctx, tx, pins, before, termsVersions)
	if err != nil {
		return err
	}
	end, refused, err := s.releaseEndTx(ctx, tx, ready)
	if err != nil {
		return err
	}
	if blockers = append(blockers, refused...); len(blockers) > 0 {
		return PublishConflictError{Blockers: blockers}
	}

	result := writeResult{change: deploy.Change{Kind: deploy.KindPublish, Summary: fmt.Sprintf("Published release '%s'", releaseName)}}
	if u != nil {
		result.change.ActorID = &u.ID
	}
	for _, p := range ready {
		m := end.member(p.EntryID)
		written, err := s.publishPinnedEntryTx(ctx, tx, p, m, u)
		if err != nil {
			return fmt.Errorf("%q cannot be published: %w", p.Title, err)
		}
		result.tags = append(result.tags, written.tags...)
		result.events = append(result.events, written.events...)
		if err := s.writeFollowersTx(ctx, tx, m.followers, u, &result); err != nil {
			return err
		}
	}
	return s.queueTx(ctx, tx, result)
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

// releasePin is a pin that can go live as far as its entry alone is concerned.
type releasePin struct {
	PinnedEntry
	before Entry
	// kept is the newer content that stays as the entry's working draft, nil
	// when there is none.
	kept *draft
}

// readyPinsTx sorts out the pins that cannot go live whatever else the release
// holds, and says why.
func readyPinsTx(ctx context.Context, tx pgx.Tx, pins []PinnedEntry, before []Entry, termsVersions map[uuid.UUID]int) (ready []releasePin, blockers []PublishBlocker, err error) {
	for i, pin := range pins {
		e := before[i]
		block := func(reason string) {
			blockers = append(blockers, PublishBlocker{EntryID: e.ID, Title: e.Title, Reason: reason})
		}
		// Trashing moves the version, so it is checked first to name the
		// reason a person can act on.
		if e.Status == "trash" {
			block("is in the trash")
			continue
		}
		if e.Version != pin.PinnedVersion || termsVersions[e.ID] != pin.PinnedTermsVersion {
			block("changed since it was pinned")
			continue
		}
		newest := draft{in: entryInput(e), updatedAt: e.UpdatedAt}
		if e.Status == "published" {
			var ok bool
			if newest, ok, err = draftTx(ctx, tx, e.ID, "FOR UPDATE"); err != nil {
				return nil, nil, err
			}
			if !ok {
				block("has no working draft")
				continue
			}
		}
		approved, err := approvalCurrentTx(ctx, tx, e.ID)
		if err != nil {
			return nil, nil, err
		}
		if !approved {
			block("needs approval")
		}
		reason, err := unpublishableReasonTx(ctx, tx, pin, e)
		if err != nil {
			return nil, nil, err
		}
		if reason != "" {
			block(reason)
		}
		if !approved || reason != "" {
			continue
		}
		p := releasePin{PinnedEntry: pin, before: e}
		if !sameContent(pin.input(), newest.in) {
			p.kept = &newest
		}
		ready = append(ready, p)
	}
	return ready, blockers, nil
}

func unpublishableReasonTx(ctx context.Context, tx pgx.Tx, pin PinnedEntry, before Entry) (string, error) {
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
	return "", nil
}

// releaseEndTx works out how the release of pins leaves its translation groups,
// and names the pins whose custom fields may not go live in that state.
func (s *Store) releaseEndTx(ctx context.Context, tx pgx.Tx, pins []releasePin) (groupState, []PublishBlocker, error) {
	groups := make([]uuid.UUID, len(pins))
	for i, p := range pins {
		groups[i] = p.before.TranslationGroup
	}
	now, err := groupStateTx(ctx, tx, groups...)
	if err != nil {
		return now, nil, err
	}
	end, err := s.endState(now, pins)
	if err != nil {
		return end, nil, err
	}
	reasons, err := s.pinRefusalsTx(ctx, tx, end, pins)
	if err != nil || len(reasons) == 0 {
		return end, nil, err
	}
	// A pin can be refused only because of another refused one, so the culprits
	// are taken out first and what they stood in the way of goes together.
	refused, going := slices.Clone(pins), slices.Clone(pins)
	for {
		refused = slices.DeleteFunc(refused, func(p releasePin) bool { return reasons[p.EntryID] == "" })
		culprit, left, err := s.culpritTx(ctx, tx, now, going, refused)
		if err != nil {
			return end, nil, err
		}
		if culprit == nil {
			break
		}
		going, reasons = without(going, culprit.EntryID), left
	}
	for _, p := range refused {
		going = without(going, p.EntryID)
	}
	// Each pin left out is tried again beside the ones that can go, until a
	// round lets no further one go. The ones that still cannot are named.
	for {
		var blockers []PublishBlocker
		added := false
		for _, p := range pins {
			if slices.ContainsFunc(going, func(g releasePin) bool { return g.EntryID == p.EntryID }) {
				continue
			}
			with := append(slices.Clone(going), p)
			state, err := s.endState(now, with)
			if err != nil {
				return end, nil, err
			}
			reason, err := s.pinRefusalTx(ctx, tx, state, p)
			if err != nil {
				return end, nil, err
			}
			if reason == "" {
				going, added = with, true
				continue
			}
			blockers = append(blockers, PublishBlocker{EntryID: p.EntryID, Title: p.before.Title, Reason: reason})
		}
		if !added {
			return end, blockers, nil
		}
	}
}

func without(pins []releasePin, id uuid.UUID) []releasePin {
	return slices.DeleteFunc(slices.Clone(pins), func(p releasePin) bool { return p.EntryID == id })
}

// culpritTx returns the first of refused that cannot go whatever else the
// release of going holds, or else the first without which another refused one
// can go, and why the others are then still refused. It is nil without one.
func (s *Store) culpritTx(ctx context.Context, tx pgx.Tx, now groupState, going, refused []releasePin) (*releasePin, map[uuid.UUID]string, error) {
	leaveOut := func(p releasePin) (map[uuid.UUID]string, error) {
		state, err := s.endState(now, without(going, p.EntryID))
		if err != nil {
			return nil, err
		}
		return s.pinRefusalsTx(ctx, tx, state, without(refused, p.EntryID))
	}
	for _, p := range refused {
		if s.wrongAlone(p) {
			left, err := leaveOut(p)
			return &p, left, err
		}
	}
	for _, p := range refused {
		left, err := leaveOut(p)
		if err != nil {
			return nil, nil, err
		}
		if len(left) < len(refused)-1 {
			return &p, left, nil
		}
	}
	return nil, nil, nil
}

// wrongAlone is whether p's custom fields do not fit its type, whatever the
// other entries have.
func (s *Store) wrongAlone(p releasePin) bool {
	t, err := checkType(s.model, p.Type)
	if err != nil {
		return true
	}
	values, err := model.ParseValues(p.Fields)
	if err != nil {
		return true
	}
	_, err = t.Resolve(t.Merge(values, nil))
	return err != nil
}

// pinRefusalsTx is pinRefusalTx for each of pins, without those that may go.
func (s *Store) pinRefusalsTx(ctx context.Context, tx pgx.Tx, end groupState, pins []releasePin) (map[uuid.UUID]string, error) {
	reasons := map[uuid.UUID]string{}
	for _, p := range pins {
		reason, err := s.pinRefusalTx(ctx, tx, end, p)
		if err != nil {
			return nil, err
		}
		if reason != "" {
			reasons[p.EntryID] = reason
		}
	}
	return reasons, nil
}

// endState is now with pins live and every entry that follows one of them, or
// that one of them follows, in step.
func (s *Store) endState(now groupState, pins []releasePin) (groupState, error) {
	end := now.clone()
	for _, p := range pins {
		m := end.member(p.EntryID)
		m.pinned, m.status, m.version, m.draft = true, "published", version{p.Type, p.Lang, p.Fields}, nil
		if p.kept != nil {
			m.draft = &version{p.kept.in.Type, p.kept.in.Lang, p.kept.in.fields}
		}
	}
	for _, p := range pins {
		m := end.member(p.EntryID)
		t, _ := s.model.Type(m.typ)
		source := end.source(m.group, m.typ, nil)
		if source == m {
			var err error
			if m.followers, err = s.follow(end, t, m); err != nil {
				return end, err
			}
			continue
		}
		values, err := model.ParseValues(source.fields)
		if err != nil {
			return end, err
		}
		// The draft keeps what the editor changed after the pin, so only the pin
		// is compared with the source.
		if m.fields, m.changed, err = withShared(t, m.fields, values); err != nil {
			return end, err
		}
	}
	return end, nil
}

// pinRefusalTx says why p, or a translation that follows it, may not have the
// custom fields it has in end, and is empty when they may. It leaves p's fields
// in end as they are stored.
func (s *Store) pinRefusalTx(ctx context.Context, tx pgx.Tx, end groupState, p releasePin) (string, error) {
	m := end.member(p.EntryID)
	check := func() error {
		t, err := checkType(s.model, m.typ)
		if err != nil {
			return err
		}
		if len(m.changed) > 0 {
			return refuseField(m.changed[0], "is pinned with a value that would not go live, because every language has the one of the entry this one translates: "+
				"publish or change that entry first, then pin this one again")
		}
		values, err := model.ParseValues(m.fields)
		if err != nil {
			return err
		}
		if m.fields, err = s.checkValuesTx(ctx, tx, t, t.Merge(values, nil), m.lang, m.id, end); err != nil {
			return err
		}
		return s.checkFollowersTx(ctx, tx, t, m.followers, end)
	}
	err := check()
	if invalid, ok := errors.AsType[ValidationError](err); ok {
		return "cannot go live: " + invalid.Msg, nil
	}
	return "", err
}

// publishPinnedEntryTx puts p on the site with the custom fields of m, the
// state the release leaves it in.
func (s *Store) publishPinnedEntryTx(ctx context.Context, tx pgx.Tx, p releasePin, m *member, u *auth.User) (writeResult, error) {
	before, in := p.before, p.input()
	in.fields = m.fields
	// The editor kept the pin while the content moved on: the pin goes live and
	// the newer content stays as the working draft.
	keepNewerTx := func(tx pgx.Tx) error {
		if p.kept == nil {
			return nil
		}
		return restoreDraftTx(ctx, tx, before.ID, *p.kept, u)
	}
	if before.Status == "published" {
		manageRedirects := u == nil || u.Has(auth.CapRedirectsManage)
		return s.writeLockedResultTx(ctx, tx, before, u, false, nil, manageRedirects, func(tx pgx.Tx) (Entry, error) {
			if err := applyDraftTermsTx(ctx, tx, before.ID); err != nil {
				return Entry{}, err
			}
			if _, _, err := takeDraftTx(ctx, tx, before.ID); err != nil {
				return Entry{}, err
			}
			if err := s.saveRevisionTx(ctx, tx, before, in, u); err != nil {
				return Entry{}, err
			}
			e, err := s.applyTx(ctx, tx, before.ID, in)
			if err != nil {
				return Entry{}, err
			}
			if err := keepNewerTx(tx); err != nil {
				return Entry{}, err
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
		if err := keepNewerTx(tx); err != nil {
			return Entry{}, err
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
