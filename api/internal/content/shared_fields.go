package content

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/auth"
	"gocms/api/internal/model"
)

// groupState is the entries of some translation groups as the database has them
// or as a write leaves them. A check that compares an entry with others looks
// here first, so a release, which changes many entries at once, is checked
// against its end only and never against a state on the way there.
type groupState struct {
	// members is in the order of their ids.
	members     []*member
	defaultLang string
	// gated is whether the site requires approval.
	gated bool
}

type member struct {
	id, group uuid.UUID
	author    *uuid.UUID
	status    string
	createdAt time.Time
	// later is whether the entry goes live later without another decision.
	later bool
	// version is the entry itself, was the same before the write, and draft its
	// working draft, nil without one.
	version
	was   version
	draft *version
	// changedAt is when the entry itself last changed before the write. draftAt
	// is when its draft was last saved or got shared values, and the zero time
	// when the entry changed since or the draft has terms of its own: a change
	// of terms sets the same column without looking at the fields.
	changedAt, draftAt time.Time
	// firstPublished is whether the entry is still as it was first published, so
	// its working draft began with the values it has.
	firstPublished bool
	// pinned is whether a release puts the entry on the site.
	pinned bool
	// changed and draftChanged are the shared fields that take gave another value.
	changed, draftChanged []model.FieldDef
	// draftFollows is whether take found no shared value of the draft's own.
	draftFollows bool
	// followers are the translations that change with this entry.
	followers []*member
	// keepsSchedule is whether the change leaves the entry's approval, schedule
	// and pin standing.
	keepsSchedule bool
}

// version is an entry's content as far as its custom fields go.
type version struct {
	typ, lang string
	fields    json.RawMessage
}

// groupStateTx reads the entries of groups. A caller that writes on the strength
// of them holds the groups locked.
func groupStateTx(ctx context.Context, tx pgx.Tx, groups ...uuid.UUID) (groupState, error) {
	var state groupState
	rows, err := tx.Query(ctx, `SELECT e.id, e.translation_group, e.author_id, e.status, e.created_at, `+goesLiveLaterSQL+`,
			e.type, e.lang, e.fields, coalesce(d.type, ''), coalesce(d.lang, ''), d.fields,
			e.updated_at, coalesce(e.updated_at = e.published_at, false),
			CASE WHEN d.updated_at >= e.updated_at AND NOT d.has_terms THEN d.updated_at END,
			coalesce((SELECT code FROM languages WHERE is_default), ''), coalesce((SELECT require_approval FROM site_settings), false)
		FROM entries e LEFT JOIN entry_drafts d ON d.entry_id = e.id
		WHERE e.translation_group = ANY($1) ORDER BY e.id`, groups)
	if err != nil {
		return state, err
	}
	state.members, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (*member, error) {
		var m member
		var draft version
		var draftAt *time.Time
		err := row.Scan(&m.id, &m.group, &m.author, &m.status, &m.createdAt, &m.later, &m.typ, &m.lang, &m.fields,
			&draft.typ, &draft.lang, &draft.fields, &m.changedAt, &m.firstPublished, &draftAt, &state.defaultLang, &state.gated)
		m.was = m.version
		if draftAt != nil {
			m.draftAt = *draftAt
		}
		if draft.fields != nil {
			m.draft = &draft
		}
		return &m, err
	})
	return state, err
}

func (g groupState) clone() groupState {
	g.members = slices.Clone(g.members)
	for i, m := range g.members {
		m := *m
		if m.draft != nil {
			draft := *m.draft
			m.draft = &draft
		}
		g.members[i] = &m
	}
	return g
}

// member returns the entry with this id, or nil.
func (g groupState) member(id uuid.UUID) *member {
	i, ok := slices.BinarySearchFunc(g.members, id, func(m *member, id uuid.UUID) int { return bytes.Compare(m.id[:], id[:]) })
	if !ok {
		return nil
	}
	return g.members[i]
}

// changedBy returns the entry whose pin gives m the fields it has in g: m
// itself or the source it follows. It is the nil id when no pin does.
func (g groupState) changedBy(m *member) uuid.UUID {
	if !m.pinned {
		m = g.source(m.group, m.typ, nil)
	}
	if m == nil || !m.pinned {
		return uuid.Nil
	}
	return m.id
}

// had is whether m already had value in field f before the write, as an entry
// of type t in lang.
func (m *member) had(t model.TypeDef, f model.FieldDef, value json.RawMessage, lang string) bool {
	if m.was.typ != t.Key || m.was.lang != lang {
		return false
	}
	was, err := model.ParseValues(m.was.fields)
	return err == nil && sameValue(t.Visible(was)[f.Key], value)
}

// versions returns the entry itself and its working draft, if it has one.
func (m *member) versions() []version {
	if m.draft == nil {
		return []version{m.version}
	}
	return []version{m.version, *m.draft}
}

// source returns the entry of type typ in group whose shared fields the others
// have, or nil: the one in the default language, or the oldest when there is
// none. Ahead of that, an entry in the trash comes after one that is not, an
// entry that takes the type with this write after those that have it, and an
// imported one after those the site had.
func (g groupState) source(group uuid.UUID, typ string, imported []uuid.UUID) *member {
	rank := func(m *member) (n int) {
		for i, after := range []bool{m.lang != g.defaultLang, m.was.typ != typ, m.status == "trash", slices.Contains(imported, m.id)} {
			if after {
				n |= 1 << i
			}
		}
		return n
	}
	var first *member
	for _, m := range g.members {
		if m.group == group && m.typ == typ && (first == nil || cmp.Or(cmp.Compare(rank(m), rank(first)), m.createdAt.Compare(first.createdAt)) < 0) {
			first = m
		}
	}
	return first
}

// take gives m and its working draft the shared values of from, as far as they
// are of type t. A value of the draft stays unless inherited proves that it came
// from there: publishing it is refused until the editor settles it
// (checkPendingShared).
func (s *Store) take(g groupState, m *member, t model.TypeDef, from *member, source model.Values) (err error) {
	if m.typ == t.Key {
		if m.fields, m.changed, err = withShared(t, m.fields, source); err != nil {
			return err
		}
	}
	if m.draft == nil || m.draft.typ != t.Key {
		return nil
	}
	origins := g.inherited(m, from)
	if origins == nil {
		return nil
	}
	own, err := model.ParseValues(m.draft.fields)
	if err != nil {
		return err
	}
	own, source, m.draftFollows = t.Visible(own), maps.Clone(source), true
	for _, origin := range origins {
		carried, err := s.carryFields(origin.typ, t.Key, origin.fields)
		if err != nil {
			return err
		}
		before, err := model.ParseValues(carried)
		if err != nil {
			return err
		}
		before = t.Visible(before)
		for _, f := range t.Shared() {
			if !sameValue(own[f.Key], before[f.Key]) {
				source[f.Key], m.draftFollows = own[f.Key], false
			}
		}
	}
	m.draft.fields, m.draftChanged, err = withShared(t, m.draft.fields, source)
	return err
}

// inherited returns the versions that a shared value of m's draft has to equal
// to have come from there, or nil when even then it need not have: the editor
// can have chosen the value before from, or m itself, got the same one.
func (g groupState) inherited(m, from *member) []version {
	switch {
	case m.typ == m.draft.typ:
		// Not a change of the draft's: it shows what the entry does.
		return []version{m.was}
	case from.was.typ == m.draft.typ:
		// Every save of the draft gives it the values of its type's source.
		if !m.draftAt.Before(from.changedAt) {
			return []version{from.was}
		}
	case from.was.typ == m.was.typ && m.firstPublished && g.followed(m, from):
		// The draft began with the values that the entry had from its source.
		return []version{m.was, from.was}
	}
	return nil
}

// followed is whether from was the source of m's shared fields before the write.
func (g groupState) followed(m, from *member) bool {
	before := groupState{defaultLang: g.defaultLang}
	for _, o := range g.members {
		if o.group == m.group {
			was := *o
			was.version = o.was
			before.members = append(before.members, &was)
		}
	}
	return before.source(m.group, m.was.typ, nil).id == from.id
}

// withShared is stored with the shared fields of source, and the ones that then
// show another value.
func withShared(t model.TypeDef, stored json.RawMessage, source model.Values) (fields json.RawMessage, changed []model.FieldDef, err error) {
	values, err := model.ParseValues(stored)
	if err != nil {
		return nil, nil, err
	}
	after := t.WithShared(values, source)
	before, now := t.Visible(values), t.Visible(after)
	for _, f := range t.Shared() {
		if !sameValue(before[f.Key], now[f.Key]) {
			changed = append(changed, f)
		}
	}
	fields, err = after.JSON()
	return fields, changed, err
}

// follow gives the entries that no release pins the shared values of source, and
// returns those that change.
func (s *Store) follow(state groupState, t model.TypeDef, source *member) ([]*member, error) {
	values, err := model.ParseValues(source.fields)
	if err != nil {
		return nil, err
	}
	var followers []*member
	for _, m := range state.members {
		if m == source || m.pinned || m.group != source.group || m.typ != t.Key && (m.draft == nil || m.draft.typ != t.Key) {
			continue
		}
		if err := s.take(state, m, t, source, values); err != nil {
			return nil, err
		}
		if len(m.changed)+len(m.draftChanged) > 0 {
			m.keepsSchedule = source.status == "published" || !state.gated
			followers = append(followers, m)
		}
	}
	return followers, nil
}

// checkFollowersTx refuses shared values that would take a follower over the
// size limit, or give it a unique value that is in use or a link it may not have.
func (s *Store) checkFollowersTx(ctx context.Context, tx pgx.Tx, t model.TypeDef, followers []*member, state groupState) error {
	check := func(m *member, v version, changed []model.FieldDef) error {
		if len(changed) == 0 {
			return nil
		}
		if StoredSize(v.fields) > MaxFieldsBytes {
			return refuseField(changed[0], fmt.Sprintf("is shared with a translation whose fields would then take more than %d KiB together", MaxFieldsBytes>>10))
		}
		values, err := model.ParseValues(v.fields)
		if err != nil {
			return err
		}
		// The source can have kept a link whose target changed type since.
		copied := t
		copied.Fields = changed
		if err := s.checkLinksTx(ctx, tx, copied, values, state); err != nil {
			return err
		}
		for _, f := range changed {
			if err := checkUniqueTx(ctx, tx, t, f, values, v.lang, m.id, state); err != nil {
				return err
			}
		}
		return nil
	}
	for _, m := range followers {
		if err := check(m, m.version, m.changed); err != nil {
			return err
		}
		if m.draft != nil {
			if err := check(m, *m.draft, m.draftChanged); err != nil {
				return err
			}
		}
	}
	return nil
}

// followersTx returns the entries that get other shared fields from source,
// which editor just wrote over before, none when source follows another one
// itself. A caller holds the whole group locked. Until source is live, changing
// it must not change a translation that is live or goes live later for someone
// who may not publish that translation, or past the approval the site requires.
func (s *Store) followersTx(ctx context.Context, tx pgx.Tx, before, source Entry, editor *auth.User) ([]*member, error) {
	t, _ := s.model.Type(source.Type)
	if len(t.Shared()) == 0 {
		return nil, nil
	}
	state, err := groupStateTx(ctx, tx, source.TranslationGroup)
	if err != nil {
		return nil, err
	}
	first := state.source(source.TranslationGroup, t.Key, nil)
	if first == nil || first.id != source.ID {
		return nil, nil
	}
	first.was, first.changedAt = version{before.Type, before.Lang, before.fields}, before.UpdatedAt
	followers, err := s.follow(state, t, first)
	if err != nil {
		return nil, err
	}
	for _, m := range followers {
		if first.status == "published" || (m.status != "published" || len(m.changed) == 0) && !m.later {
			continue
		}
		f := slices.Concat(m.changed, m.draftChanged)[0]
		if editor != nil && !auth.CanPublishEntry(editor, m.author) {
			return nil, refuseField(f, "also shows on a translation that is live or scheduled, so only someone who may publish that translation can change it")
		}
		if state.gated {
			return nil, refuseField(f, "also shows on a translation that is live or scheduled; the site requires approval, so publish this entry first and change it there")
		}
	}
	return followers, s.checkFollowersTx(ctx, tx, t, followers, state)
}

// shareFieldsTx copies the shared fields of source, which was before, to the
// entries followersTx finds, and adds to result what that changes on the public
// site.
func (s *Store) shareFieldsTx(ctx context.Context, tx pgx.Tx, before, source Entry, editor *auth.User, result *writeResult) error {
	followers, err := s.followersTx(ctx, tx, before, source, editor)
	if err != nil {
		return err
	}
	return s.writeFollowersTx(ctx, tx, followers, editor, result)
}

func (s *Store) writeFollowersTx(ctx context.Context, tx pgx.Tx, followers []*member, editor *auth.User, result *writeResult) error {
	for _, m := range followers {
		if len(m.draftChanged) > 0 {
			if _, err := tx.Exec(ctx, `UPDATE entry_drafts SET fields = $2,
				updated_at = CASE WHEN $3 THEN now() ELSE updated_at END WHERE entry_id = $1`, m.id, m.draft.fields, m.draftFollows); err != nil {
				return err
			}
		}
		text, adminText := s.fieldsText(m.typ, m.fields)
		e, err := ScanEntry(tx.QueryRow(ctx, `UPDATE entries SET fields = $2, fields_text = $3, fields_admin_text = $4,
			version = version + 1, updated_at = now() WHERE id = $1 RETURNING `+EntryCols, m.id, m.fields, text, adminText))
		if err != nil {
			return err
		}
		if m.keepsSchedule {
			if err := keepScheduleTx(ctx, tx, m.id); err != nil {
				return err
			}
		}
		if err := publishEntryChangedTx(ctx, tx, e, editor); err != nil {
			return err
		}
		if e.Status != "published" || len(m.changed) == 0 {
			continue
		}
		termTags, err := entryTermTagsTx(ctx, tx, e.ID)
		if err != nil {
			return err
		}
		result.tags = append(result.tags, "entry:"+e.ID.String(), "group:"+e.TranslationGroup.String(), "list:"+e.Type+":"+e.Lang)
		result.tags = append(result.tags, termTags...)
		result.events = append(result.events, entryEvent{name: EventUpdated, entry: e})
	}
	return nil
}
