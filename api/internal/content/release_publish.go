package content

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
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
	CommentsClosed     bool
	// Fields is the entry's StoredFields at the pin.
	Fields json.RawMessage
}

func (p PinnedEntry) input() Input {
	return Input{
		Type:           p.Type,
		Slug:           p.Slug,
		Lang:           p.Lang,
		Title:          p.Title,
		Body:           p.Body,
		SEO:            p.SEO,
		CoverMediaID:   OptionalID{Set: true, ID: p.CoverMediaID},
		Excerpt:        &p.Excerpt,
		CommentsClosed: &p.CommentsClosed,
		fields:         p.Fields,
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
	ready, blockers, err := s.readyPinsTx(ctx, tx, pins, before, termsVersions)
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

	// An entry that moves locks the redirects, and a rename or merge of a term
	// takes them after the term, so the terms the drafts add come first.
	if _, err := tx.Exec(ctx, `SELECT 1 FROM terms WHERE id IN (SELECT term_id FROM entry_draft_terms WHERE entry_id = ANY($1))
		ORDER BY id FOR KEY SHARE`, ids); err != nil {
		return err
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
func (s *Store) readyPinsTx(ctx context.Context, tx pgx.Tx, pins []PinnedEntry, before []Entry, termsVersions map[uuid.UUID]int) (ready []releasePin, blockers []PublishBlocker, err error) {
	if err := lockPinAddressesTx(ctx, tx, pins, before); err != nil {
		return nil, nil, err
	}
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
		reason, err := s.unpublishableReasonTx(ctx, tx, pin, e)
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

func (s *Store) unpublishableReasonTx(ctx context.Context, tx pgx.Tx, pin PinnedEntry, before Entry) (string, error) {
	in := pin.input()
	live := before
	if before.Status != "published" {
		live = Entry{} // see checkGoesLiveTx
	}
	if err := s.checkReservedPathTx(ctx, tx, live, in); err != nil {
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
	if movesTo(before, in) {
		reservation, err := addressReservationTx(ctx, tx, before.ID, before.TranslationGroup, in)
		if err != nil {
			return "", err
		}
		if reservation != nil {
			return addressReservedReason, nil
		}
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
	going := slices.Clone(pins)
	refusals, err := s.pinRefusalsTx(ctx, tx, end, going)
	if err != nil {
		return end, nil, err
	}
	state := end
	for len(refusals) > 0 {
		wrong := culprits(going, refusals)
		going = slices.DeleteFunc(going, func(p releasePin) bool { return slices.Contains(wrong, p.EntryID) })
		without, err := s.endState(now, going)
		if err != nil {
			return end, nil, err
		}
		again, err := s.affected(state, without, wrong, going, refusals)
		if err != nil {
			return end, nil, err
		}
		found, err := s.pinRefusalsTx(ctx, tx, without, again)
		if err != nil {
			return end, nil, err
		}
		for _, id := range wrong {
			delete(refusals, id)
		}
		for _, p := range again {
			delete(refusals, p.EntryID)
		}
		maps.Copy(refusals, found)
		state = without
	}
	// A pin left out can go after all when the one it stood against is out too.
	// The ones that still cannot are named.
	for {
		var blockers []PublishBlocker
		added := false
		for _, p := range pins {
			if slices.ContainsFunc(going, func(g releasePin) bool { return g.EntryID == p.EntryID }) {
				continue
			}
			all := append(slices.Clone(going), p)
			with, err := s.endState(now, all)
			if err != nil {
				return end, nil, err
			}
			// Its own refusal comes first, which saves a look at the others.
			own, err := s.pinRefusalTx(ctx, tx, with, p)
			if err != nil {
				return end, nil, err
			}
			reason := own.problem
			if reason == "" {
				others, err := s.affected(state, with, []uuid.UUID{p.EntryID}, going, nil)
				if err != nil {
					return end, nil, err
				}
				other, err := s.firstRefusalTx(ctx, tx, with, others)
				if err != nil {
					return end, nil, err
				}
				if other.problem == "" {
					going, state, added = all, with, true
					continue
				}
				// The reader of this reason may not be allowed to see the other entry.
				reason = "it does not go with another entry of the release: " + other.problem
			}
			blockers = append(blockers, PublishBlocker{EntryID: p.EntryID, Title: p.before.Title, Reason: "cannot go live: " + reason})
		}
		if !added {
			return end, blockers, nil
		}
	}
}

// affected returns the pins of going whose refusal may be another one in after
// than in before, or be there in only one of them. The states differ in the
// translation groups of the entries moved, and refusals are those of before.
func (s *Store) affected(before, after groupState, moved []uuid.UUID, going []releasePin, refusals map[uuid.UUID]pinRefusal) ([]releasePin, error) {
	groups := map[uuid.UUID]bool{}
	for _, id := range moved {
		groups[after.member(id).group] = true
	}
	// What another pin can be refused for: a unique value one of the groups has,
	// and an entry of theirs whose type is another one now.
	taken := map[string]bool{}
	for i, m := range after.members {
		if !groups[m.group] {
			continue
		}
		if m.typ != before.members[i].typ {
			taken[m.id.String()] = true
		}
		for _, v := range m.versions() {
			unique, _, err := s.claims(v)
			if err != nil {
				return nil, err
			}
			for _, value := range unique {
				taken[value] = true
			}
		}
	}
	var out []releasePin
	for _, p := range going {
		m := after.member(p.EntryID)
		cause := before.member(refusals[p.EntryID].because)
		again := groups[m.group] || cause != nil && groups[cause.group]
		for _, checked := range append([]*member{m}, m.followers...) {
			for _, v := range checked.versions() {
				if again || len(taken) == 0 {
					break
				}
				unique, links, err := s.claims(v)
				if err != nil {
					return nil, err
				}
				again = slices.ContainsFunc(slices.Concat(unique, links), func(claim string) bool { return taken[claim] })
			}
		}
		if again {
			out = append(out, p)
		}
	}
	return out, nil
}

// claims returns the values of v that no other entry may have, in one form for
// equal values, and the ids of the entries it links to.
func (s *Store) claims(v version) (unique, links []string, err error) {
	t, _ := s.model.Type(v.typ)
	values, err := model.ParseValues(v.fields)
	if err != nil {
		return nil, nil, err
	}
	values = t.Visible(values)
	for _, f := range t.Fields {
		if f.Kind == model.KindReference {
			for _, id := range f.IDs(values) {
				links = append(links, id.String())
			}
		}
		if f.Unique && values.Has(f.Key) {
			var value any
			if err := json.Unmarshal(values[f.Key], &value); err != nil {
				return nil, nil, err
			}
			unique = append(unique, fmt.Sprintf("%s %s %s %v", v.typ, v.lang, f.Key, value))
		}
	}
	return unique, links, nil
}

// pinRefusalsTx is why each of pins that may not go live in end may not.
func (s *Store) pinRefusalsTx(ctx context.Context, tx pgx.Tx, end groupState, pins []releasePin) (map[uuid.UUID]pinRefusal, error) {
	refusals := map[uuid.UUID]pinRefusal{}
	for _, p := range pins {
		refusal, err := s.pinRefusalTx(ctx, tx, end, p)
		if err != nil {
			return nil, err
		}
		if refusal.problem != "" {
			refusals[p.EntryID] = refusal
		}
	}
	return refusals, nil
}

// firstRefusalTx is the refusal of the first of pins that may not go live in
// end, empty when they all may.
func (s *Store) firstRefusalTx(ctx context.Context, tx pgx.Tx, end groupState, pins []releasePin) (pinRefusal, error) {
	for _, p := range pins {
		if refusal, err := s.pinRefusalTx(ctx, tx, end, p); err != nil || refusal.problem != "" {
			return refusal, err
		}
	}
	return pinRefusal{}, nil
}

// pinRefusal is why a pin may not go live, empty when it may, and the entry of
// the release whose pin is the cause, if one is.
type pinRefusal struct {
	problem string
	because uuid.UUID
}

// culprits returns the refused pins to leave out before the rest is looked at
// again. First come the ones that no other pin is the cause of: they are wrong
// whatever else goes. When every refusal has a cause, it returns one pin that
// others wait for: one of a circle that stand in each other's way, or else one
// that is refused for a pin that may go. Which of two pins that exclude each
// other stays is not defined.
func culprits(pins []releasePin, refusals map[uuid.UUID]pinRefusal) []uuid.UUID {
	var wrong []uuid.UUID
	for _, p := range pins {
		if refusal, ok := refusals[p.EntryID]; ok && (refusal.because == uuid.Nil || refusal.because == p.EntryID) {
			wrong = append(wrong, p.EntryID)
		}
	}
	if len(wrong) > 0 {
		return wrong
	}
	for _, p := range pins {
		if _, ok := refusals[p.EntryID]; !ok {
			continue
		}
		last, circle := p.EntryID, true
		for range refusals {
			cause := refusals[last].because
			if _, refused := refusals[cause]; !refused {
				circle = false
				break
			}
			last = cause
		}
		if circle {
			return []uuid.UUID{last}
		}
		if wrong == nil {
			wrong = []uuid.UUID{last}
		}
	}
	return wrong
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
func (s *Store) pinRefusalTx(ctx context.Context, tx pgx.Tx, end groupState, p releasePin) (pinRefusal, error) {
	m := end.member(p.EntryID)
	check := func() error {
		t, err := checkType(s.model, m.typ)
		if err != nil {
			return err
		}
		// Whoever publishes a release does not see what each entry of it replaces.
		if m.was.typ != t.Key {
			if err := checkReplacesTrash(t, end, m.id, m.group, func(*member) bool { return false }); err != nil {
				return err
			}
		}
		if len(m.changed) > 0 {
			return refuseFieldBecause(end.changedBy(end.source(m.group, m.typ, nil)), m.changed[0], "is pinned with a value that would not go live, because every language has the one of the entry this one translates: "+
				"publish or change that entry first, then pin this one again")
		}
		values, err := model.ParseValues(m.fields)
		if err != nil {
			return err
		}
		fields, err := s.checkValuesTx(ctx, tx, t, t.Merge(values, nil), m.lang, m.id, end)
		if err != nil {
			return err
		}
		m.fields = fields
		return s.checkFollowersTx(ctx, tx, t, m.followers, end)
	}
	err := check()
	if invalid, ok := errors.AsType[ValidationError](err); ok {
		return pinRefusal{invalid.Msg, invalid.because}, nil
	}
	return pinRefusal{}, err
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
			body = $6, seo = $7, cover_media_id = $8, excerpt = $9, comments_closed = $14, status = 'published', draft_id = gen_random_uuid(),
			published_at = coalesce(published_at, now()), published_by = $10, version = version + 1, updated_at = now(),
			fields = $11, fields_text = $12, fields_admin_text = $13
			WHERE id = $1 RETURNING `+EntryCols,
			before.ID, in.Type, in.Slug, in.Lang, in.Title, in.Body, in.SEO, in.CoverMediaID.ID, *in.Excerpt, editorID(u), in.fields, text, adminText, *in.CommentsClosed))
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
		Type:           e.Type,
		Slug:           e.Slug,
		Lang:           e.Lang,
		Title:          e.Title,
		Body:           e.Body,
		SEO:            e.SEO,
		CoverMediaID:   OptionalID{Set: true, ID: e.CoverMediaID},
		Excerpt:        &e.Excerpt,
		CommentsClosed: &e.CommentsClosed,
		fields:         e.fields,
	}
}

// sameContent reports whether two inputs hold the same published fields.
func sameContent(a, b Input) bool {
	return a.Type == b.Type && a.Slug == b.Slug && a.Lang == b.Lang && a.Title == b.Title &&
		*a.Excerpt == *b.Excerpt && *a.CommentsClosed == *b.CommentsClosed && sameID(a.CoverMediaID.ID, b.CoverMediaID.ID) &&
		bytes.Equal(a.Body, b.Body) && bytes.Equal(a.SEO, b.SEO) && fieldsEqual(a.fields, b.fields)
}

// restoreDraftTx puts a draft that publishing took back as the entry's working
// draft. Its schedule is not kept: the draft is no longer the one that was
// scheduled once its base went live.
func restoreDraftTx(ctx context.Context, tx pgx.Tx, id uuid.UUID, d draft, u *auth.User) error {
	_, err := tx.Exec(ctx, `INSERT INTO entry_drafts (entry_id, type, slug, lang, title, body, seo, updated_by, cover_media_id, excerpt, comments_closed, updated_at, fields)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)`,
		id, d.in.Type, d.in.Slug, d.in.Lang, d.in.Title, d.in.Body, d.in.SEO, editorID(u), d.in.CoverMediaID.ID, *d.in.Excerpt, *d.in.CommentsClosed, d.updatedAt, d.in.fields)
	return err
}
