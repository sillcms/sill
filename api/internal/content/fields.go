package content

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/auth"
	"gocms/api/internal/db"
	"gocms/api/internal/deploy"
	"gocms/api/internal/model"
	"gocms/api/internal/model/types"
)

// MaxFieldsBytes is the most an entry's custom fields may take together,
// counted as StoredSize does.
const MaxFieldsBytes = 256 << 10

// DeclaredModel is the model of the types package. A wrong declaration fails
// that package's own test and stops the server before any store exists.
var DeclaredModel = sync.OnceValue(func() *model.Model {
	m, err := types.Model()
	if err != nil {
		panic(err)
	}
	return m
})

// WithModel replaces the declared content model the store checks entries
// against.
func (s *Store) WithModel(m *model.Model) *Store {
	s.model = m
	return s
}

// Model is the content model the store checks entries against.
func (s *Store) Model() *model.Model { return s.model }

// StoredFields is e's custom field values as they are stored, including values
// of fields the model no longer declares. Clients get Fields instead.
func (e Entry) StoredFields() json.RawMessage { return e.fields }

// WithStoredFields is e with the custom fields another version of it stored
// while its type was typ, as StoredFields returned them.
func (s *Store) WithStoredFields(e Entry, typ string, stored json.RawMessage) (Entry, error) {
	var err error
	if e.fields, err = s.carryFields(typ, e.Type, stored); err != nil {
		return Entry{}, err
	}
	return s.show(e), nil
}

// carryFields is what an entry of type to keeps of custom fields stored while
// its type was from. Stored values that can come from another type, in a save,
// a revision or a release pin, reach an entry only through it: the new type may
// show to everyone what the old one kept admin-only.
func (s *Store) carryFields(from, to string, stored json.RawMessage) (json.RawMessage, error) {
	if from == to {
		return stored, nil
	}
	values, err := model.ParseValues(stored)
	if err != nil {
		return nil, fmt.Errorf("decode stored fields: %w", err)
	}
	was, _ := s.model.Type(from)
	is, _ := s.model.Type(to)
	carried, err := is.Carry(was, values).JSON()
	if err != nil {
		return nil, err
	}
	return withFocusKeyword(carried, FocusKeyword(stored))
}

// show sets the custom fields a client may see on an entry the store read.
func (s *Store) show(e Entry) Entry {
	if e.BodyOmitted {
		return e
	}
	e.Fields, e.openFields = s.visibleFields(e.Type, e.fields)
	e.FocusKeyword = FocusKeyword(e.fields)
	if e.Live != nil {
		live := *e.Live
		live.Fields, live.openFields = s.visibleFields(live.typ, live.fields)
		e.Live = &live
	}
	return e
}

func (s *Store) showAll(list []Entry) []Entry {
	for i := range list {
		list[i] = s.show(list[i])
	}
	return list
}

// visibleFields is what stored values show, and the same without admin-only
// fields.
func (s *Store) visibleFields(typ string, stored json.RawMessage) (all, open json.RawMessage) {
	all = s.projectFields(typ, stored, model.TypeDef.Visible)
	return all, s.projectFields(typ, all, model.TypeDef.WithoutAdminOnly)
}

func (s *Store) projectFields(typ string, raw json.RawMessage, project func(model.TypeDef, model.Values) model.Values) json.RawMessage {
	t, _ := s.model.Type(typ)
	values, err := model.ParseValues(raw)
	if err != nil {
		return json.RawMessage(`{}`)
	}
	out, err := project(t, values).JSON()
	if err != nil {
		return json.RawMessage(`{}`)
	}
	return out
}

// PublicFields is the custom field projection a visitor may read: declared
// fields, without the admin-only ones. It is computed in memory from the stored
// value the entry query already read.
func (s *Store) PublicFields(e Entry) json.RawMessage {
	_, open := s.visibleFields(e.Type, e.fields)
	return open
}

// ForReader is e as u may see it. A write answers with the entry it changed,
// so a token that may write but not read entries gets no admin-only field and
// no focus keyword.
func (e Entry) ForReader(u *auth.User) Entry {
	if u.Has(auth.CapEntriesRead) {
		return e
	}
	e.Fields, e.FocusKeyword = e.openFields, ""
	if e.Live != nil {
		live := *e.Live
		live.Fields = live.openFields
		e.Live = &live
	}
	return e
}

// MediaFieldIDs returns the media items e's custom fields name.
func (s *Store) MediaFieldIDs(e Entry) []uuid.UUID {
	// A media field holds one id.
	return s.fieldIDs(e, model.KindMedia, 1)
}

// ValidateFor is Validate plus the content model: the type is declared, the
// custom fields are ones it takes, and a new entry with them lacks no required
// one. It cannot see the database, so it does not check that a linked file or
// entry exists, and an entry in a translation group may leave out a required
// field that the group shares: its source can have the value. None can clear it.
func (in *Input) ValidateFor(m *model.Model) error {
	if err := in.validate(); err != nil {
		return err
	}
	t, changes, err := in.checkFields(m)
	if err != nil {
		return err
	}
	if in.TranslationGroup != nil {
		t.Fields = slices.Clone(t.Fields)
		for i, f := range t.Fields {
			_, sent := changes[f.Key]
			t.Fields[i].Required = f.Required && (f.Translatable || sent)
		}
	}
	_, err = t.Resolve(t.Merge(nil, changes))
	return fieldError(err)
}

// validate is Input.validate plus the type and the values u sent. A caller who
// may not read entries cannot set the focus keyword or an admin-only field:
// from a unique or shared value that is refused, or a save that changes
// nothing, they could tell whether they guessed the stored one. A nil u is an
// internal caller.
func (s *Store) validate(in *Input, u *auth.User) error {
	if err := in.validate(); err != nil {
		return err
	}
	t, changes, err := in.checkFields(s.model)
	if err != nil || u == nil || in.restore || u.Has(auth.CapEntriesRead) {
		return err
	}
	if in.FocusKeyword != nil {
		return ValidationError{Msg: "focus_keyword is admin-only: setting it needs the right to read entries (entries:read)", Field: "focus_keyword"}
	}
	for _, f := range t.Fields {
		if _, sent := changes[f.Key]; sent && f.AdminOnly {
			return refuseField(f, "is admin-only: setting it needs the right to read entries (entries:read)")
		}
	}
	return nil
}

func checkType(m *model.Model, typ string) (model.TypeDef, error) {
	t, ok := m.Type(typ)
	if !ok {
		return t, ValidationError{Msg: "type must be one of " + strings.Join(m.TypeKeys(), ", "), Field: "type"}
	}
	return t, nil
}

func (in *Input) checkFields(m *model.Model) (model.TypeDef, model.Values, error) {
	t, err := checkType(m, in.Type)
	if err != nil {
		return t, nil, err
	}
	if StoredSize(in.Fields) > MaxFieldsBytes {
		return t, nil, fieldsTooLarge()
	}
	values, err := model.ParseValues(in.Fields)
	if err != nil {
		return t, nil, ValidationError{Msg: "fields must be an object", Field: "fields"}
	}
	changes, err := t.Check(values)
	return t, changes, fieldError(err)
}

func fieldsTooLarge() error {
	return ValidationError{Msg: fmt.Sprintf("fields are too large: at most %d KiB together", MaxFieldsBytes>>10), Field: "fields"}
}

func fieldError(err error) error {
	if ve, ok := errors.AsType[model.ValueError](err); ok {
		return ValidationError{Msg: ve.Msg, Field: "fields." + ve.Key}
	}
	return err
}

func refuseField(f model.FieldDef, problem string) error {
	return refuseFieldBecause(uuid.Nil, f, problem)
}

// refuseFieldBecause is refuseField for a problem that would not be there
// without the pin of entry because, in a release.
func refuseFieldBecause(because uuid.UUID, f model.FieldDef, problem string) error {
	return ValidationError{Msg: f.Label + " " + problem, Field: "fields." + f.Key, because: because}
}

// fieldsBase is what a save's custom fields start from: the values stored
// until now, and the entry they belong to. id is nil for a new entry.
type fieldsBase struct {
	id     uuid.UUID
	group  uuid.UUID
	stored json.RawMessage
	// typ is the entry's type when stored was saved.
	typ string
	// live and liveType are the values on the entry's row and their type, which
	// differ from stored while stored is a working draft or a release pin.
	live     json.RawMessage
	liveType string
	// editor is who makes the save, nil for an internal caller.
	editor *auth.User
	// unattended is a write that nobody looks at, or that has to go through
	// another way when it is refused.
	unattended bool
	// follow takes the shared fields of a translation from its source
	// instead of refusing other values.
	follow bool
	// imported holds the ids an import created, the entry's own included. An
	// entry the site had before them is the source of its translation group.
	imported []uuid.UUID
}

func (b fieldsBase) isNew() bool { return b.id == uuid.Nil || b.imported != nil }

// resolveFieldsTx works out the custom fields a save stores, from the values
// the entry has and the ones in brings, and refuses a result the model does
// not allow. Every write of an entry's fields goes through it. An entry that has
// to leave the public site even so keeps values it already had (applyFoldedTx).
func (s *Store) resolveFieldsTx(ctx context.Context, tx pgx.Tx, in *Input, base fieldsBase) error {
	t, changes, err := in.checkFields(s.model)
	if err != nil {
		return err
	}
	if err := s.checkTypeChange(base, t); err != nil {
		return err
	}
	carried, err := s.carryFields(base.typ, t.Key, base.stored)
	if err != nil {
		return err
	}
	if in.FocusKeyword != nil {
		if carried, err = withFocusKeyword(carried, *in.FocusKeyword); err != nil {
			return err
		}
	}
	stored, err := model.ParseValues(carried)
	if err != nil {
		return fmt.Errorf("decode stored fields: %w", err)
	}
	if len(t.Fields) == 0 {
		in.fields, err = stored.JSON()
		return err
	}
	merged := t.Merge(stored, changes)
	group, err := groupStateTx(ctx, tx, base.group)
	if err != nil {
		return err
	}
	if base.id == uuid.Nil || base.liveType != t.Key {
		if err := checkTakesType(t, group, base); err != nil {
			return err
		}
	}
	if self := group.member(base.id); self != nil {
		self.typ, self.lang = t.Key, in.Lang
	}
	// A new entry does not follow one in the trash.
	leader := group.source(base.group, t.Key, base.imported)
	if leader != nil && leader.id != base.id && (base.id != uuid.Nil || leader.status != "trash") {
		source, err := model.ParseValues(leader.fields)
		if err != nil {
			return err
		}
		if !base.follow {
			if err := s.checkPendingShared(t, base, stored, changes, source); err != nil {
				return err
			}
			shown := t.Visible(stored)
			if base.isNew() {
				shown = nil
			}
			if err := checkShared(t, changes, shown, source); err != nil {
				return err
			}
		}
		merged = t.WithShared(merged, source)
	}
	if base.imported == nil {
		own := []version{{typ: base.typ, fields: base.stored}, {typ: base.liveType, fields: base.live}}
		var translations []version
		if leader != nil && leader.id != base.id {
			translations = append(translations, leader.version)
		}
		// Without entries:read an unchanged admin-only value cannot decide the
		// outcome; a restored one is refused without naming its field.
		checkAdminOnly := base.editor == nil || base.editor.Has(auth.CapEntriesRead)
		if err := checkFieldLinkLengths(t, merged, changes, s.longStoredURLs(t, own, translations...), checkAdminOnly); err != nil {
			return err
		}
	}
	in.fields, err = s.checkValuesTx(ctx, tx, t, merged, in.Lang, base.id, group)
	return err
}

// checkTakesType refuses an entry that takes type t when that could clear an
// admin-only value the caller may not see. The entries of one type in a group
// share such values, so the entry gets those of a translation that has the type,
// or an entry in the trash gets this one's. It looks at the types only, so the
// answer does not tell whether there is a value.
func checkTakesType(t model.TypeDef, group groupState, base fieldsBase) error {
	reads := base.editor == nil || base.editor.Has(auth.CapEntriesRead)
	if base.id != uuid.Nil && !reads && sharesAdminOnly(t) &&
		slices.ContainsFunc(group.members, func(m *member) bool { return m.group == base.group && m.id != base.id && m.typ == t.Key }) {
		return ValidationError{Msg: "a translation already has this type and shares its admin-only fields: changing the type needs the right to read entries (entries:read)", Field: "type"}
	}
	return checkReplacesTrash(t, group, base.id, base.group, func(m *member) bool {
		return !base.unattended && reads && (base.editor == nil || auth.CanAccessEntry(base.editor, m.author))
	})
}

func sharesAdminOnly(t model.TypeDef) bool {
	return slices.ContainsFunc(t.Shared(), func(f model.FieldDef) bool { return f.AdminOnly })
}

// checkReplacesTrash refuses an entry that takes type t while only the trash has
// one of that type in its group, when the type has a shared admin-only field:
// the entry in the trash would get the new one's values and lose its own. sees
// is whether the caller knows what that clears in an entry.
func checkReplacesTrash(t model.TypeDef, group groupState, entry, in uuid.UUID, sees func(*member) bool) error {
	if !sharesAdminOnly(t) {
		return nil
	}
	unseen := false
	for _, m := range group.members {
		if m.group != in || m.id == entry || m.typ != t.Key || m.was.typ != t.Key {
			continue
		}
		if m.status != "trash" {
			return nil
		}
		unseen = unseen || !sees(m)
	}
	if !unseen {
		return nil
	}
	return ValidationError{Msg: "a translation of this type is in the trash and would lose its admin-only fields: " +
		"restore it, delete it for good, or let someone who may open it and read entries (entries:read) save this one as that type", Field: "type"}
}

// checkValuesTx refuses custom fields that entry id, of type t in lang, may not
// have beside the entries of others, and returns them as they are stored.
func (s *Store) checkValuesTx(ctx context.Context, tx pgx.Tx, t model.TypeDef, merged model.Values, lang string, id uuid.UUID, others groupState) (json.RawMessage, error) {
	values, err := t.Resolve(merged)
	if err != nil {
		return nil, fieldError(err)
	}
	if err := s.checkLinksTx(ctx, tx, t, values, others); err != nil {
		return nil, err
	}
	for _, f := range t.Fields {
		if err := checkUniqueTx(ctx, tx, t, f, values, lang, id, others); err != nil {
			return nil, err
		}
	}
	fields, err := values.JSON()
	if err == nil && StoredSize(fields) > MaxFieldsBytes {
		return nil, fieldsTooLarge()
	}
	return fields, err
}

// checkTypeChange refuses a new type that drops an admin-only field, or makes a
// public one admin-only, from a caller who may not read entries: they cannot
// clear or set such a field directly either. It looks at the types only, so the
// answer does not tell whether the entry has a value.
func (s *Store) checkTypeChange(base fieldsBase, to model.TypeDef) error {
	if base.typ == to.Key || base.editor == nil || base.editor.Has(auth.CapEntriesRead) {
		return nil
	}
	from, _ := s.model.Type(base.typ)
	for _, f := range from.Fields {
		if f.AdminOnly && !slices.ContainsFunc(to.Fields, func(k model.FieldDef) bool { return k.Key == f.Key && k.AdminOnly }) {
			return ValidationError{Msg: "the new type drops " + f.Label + ", which is admin-only: changing the type needs the right to read entries (entries:read)", Field: "type"}
		}
	}
	for _, f := range to.Fields {
		if f.AdminOnly && slices.ContainsFunc(from.Fields, func(k model.FieldDef) bool { return k.Key == f.Key && !k.AdminOnly }) {
			return ValidationError{Msg: "the new type makes " + f.Label + " admin-only: changing the type needs the right to read entries (entries:read)", Field: "type"}
		}
	}
	// The working draft is of a type without the field, so it holds no value for
	// the live entry's to stay.
	live, _ := s.model.Type(base.liveType)
	for _, f := range to.Fields {
		declares := func(t model.TypeDef) bool {
			return slices.ContainsFunc(t.Fields, func(k model.FieldDef) bool { return k.Key == f.Key && k.AdminOnly })
		}
		if f.AdminOnly && declares(live) && !declares(from) {
			return ValidationError{Msg: "the working draft has no value for " + f.Label + ", which is admin-only: changing the type back needs the right to read entries (entries:read)", Field: "type"}
		}
	}
	return nil
}

// checkPendingShared refuses to replace a shared value that a working draft or
// pin changed with the source's. That happens when the entry became a
// translation of another after the change was made, and only sending the
// source's value gives the change up.
func (s *Store) checkPendingShared(t model.TypeDef, base fieldsBase, stored, changes, source model.Values) error {
	carried, err := s.carryFields(base.liveType, t.Key, base.live)
	if err != nil {
		return err
	}
	live, err := model.ParseValues(carried)
	if err != nil {
		return fmt.Errorf("decode live fields: %w", err)
	}
	pending, was, want := t.Visible(stored), t.Visible(live), t.Visible(source)
	if base.typ == t.Key && base.liveType != t.Key {
		// The draft took the type before there was a source to follow, so all it
		// has is its own.
		was = model.Values{}
	}
	for _, f := range t.Shared() {
		if change, sent := changes[f.Key]; sent && sameValue(change, want[f.Key]) {
			continue
		}
		if !sameValue(pending[f.Key], was[f.Key]) && !sameValue(pending[f.Key], want[f.Key]) {
			return refuseField(f, "was changed here, but this entry now follows another one with a different value: set it there, or save this one with that value")
		}
	}
	return nil
}

// checkShared refuses a new value for a shared field on a translation. The
// value it already shows is fine even when the source has another by now: the
// client only sent back what it read. shown is nil for a new entry, where a
// cleared value is one the client chose.
func checkShared(t model.TypeDef, changes, shown, source model.Values) error {
	want := t.Visible(source)
	for _, f := range t.Shared() {
		change, ok := changes[f.Key]
		if ok && !sameValue(change, want[f.Key]) && (shown == nil || !sameValue(change, shown[f.Key])) {
			return refuseField(f, "is the same in every language; change it on the entry this one translates")
		}
	}
	return nil
}

func sameValue(a, b json.RawMessage) bool {
	empty := func(raw json.RawMessage) bool { return len(raw) == 0 || string(raw) == "null" }
	if empty(a) || empty(b) {
		return empty(a) && empty(b)
	}
	return jsonEqual(a, b)
}

// checkLinksTx refuses a media field that does not name a live file of an
// allowed type, and a reference to an entry of another type or to none. An
// entry in state counts as the type it has there.
func (s *Store) checkLinksTx(ctx context.Context, tx pgx.Tx, t model.TypeDef, values model.Values, state groupState) error {
	for _, f := range t.Fields {
		ids := f.IDs(values)
		if len(ids) == 0 {
			continue
		}
		switch f.Kind {
		case model.KindMedia:
			found, err := liveMediaTx(ctx, tx, ids)
			if err != nil {
				return err
			}
			for _, id := range ids {
				mime, ok := found[id]
				if !ok {
					return refuseField(f, "must be a file in the media library")
				}
				if !f.AllowsMIME(mime) {
					return refuseField(f, "must be a file of type "+strings.Join(f.AllowedMIMETypes, " or "))
				}
			}
		case model.KindReference:
			types, err := entryTypesTx(ctx, tx, ids)
			if err != nil {
				return err
			}
			for id := range types {
				if m := state.member(id); m != nil {
					types[id] = m.typ
				}
			}
			var because uuid.UUID
			for _, id := range ids {
				if types[id] == f.TargetType {
					continue
				}
				if m := state.member(id); m == nil || !m.pinned || m.was.typ != f.TargetType {
					return s.refuseTarget(uuid.Nil, f)
				}
				because = id
			}
			if because != uuid.Nil {
				return s.refuseTarget(because, f)
			}
		}
	}
	return nil
}

func (s *Store) refuseTarget(because uuid.UUID, f model.FieldDef) error {
	target, _ := s.model.Type(f.TargetType)
	return refuseFieldBecause(because, f, "must link to an existing "+target.Singular)
}

func liveMediaTx(ctx context.Context, tx pgx.Tx, ids []uuid.UUID) (map[uuid.UUID]string, error) {
	rows, err := tx.Query(ctx, `SELECT id, mime FROM media WHERE id = ANY($1) AND status = 'live'`, ids)
	if err != nil {
		return nil, err
	}
	out := make(map[uuid.UUID]string, len(ids))
	var id uuid.UUID
	var mime string
	_, err = pgx.ForEachRow(rows, []any{&id, &mime}, func() error {
		out[id] = mime
		return nil
	})
	return out, err
}

// entryTypesTx returns the type of each entry in ids that exists.
func entryTypesTx(ctx context.Context, tx pgx.Tx, ids []uuid.UUID) (map[uuid.UUID]string, error) {
	rows, err := tx.Query(ctx, `SELECT id, type FROM entries WHERE id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	out := make(map[uuid.UUID]string, len(ids))
	var id uuid.UUID
	var typ string
	_, err = pgx.ForEachRow(rows, []any{&id, &typ}, func() error {
		out[id] = typ
		return nil
	})
	return out, err
}

// checkUniqueTx refuses a unique field's value that another entry of the type
// has in the same language, live or in its working draft. Entries in state count
// as they are there. The lock is held until tx ends, so of two saves that race
// for one value the second sees the first.
func checkUniqueTx(ctx context.Context, tx pgx.Tx, t model.TypeDef, f model.FieldDef, values model.Values, lang string, id uuid.UUID, state groupState) error {
	if !f.Unique || !values.Has(f.Key) {
		return nil
	}
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`,
		"entry-field:"+t.Key+":"+lang+":"+f.Key); err != nil {
		return err
	}
	ids := []uuid.UUID{id}
	for _, m := range state.members {
		ids = append(ids, m.id)
		for _, v := range []*version{&m.version, m.draft} {
			if m.id == id || v == nil || v.typ != t.Key || v.lang != lang {
				continue
			}
			other, err := model.ParseValues(v.fields)
			if err != nil {
				return err
			}
			if !sameValue(t.Visible(other)[f.Key], values[f.Key]) {
				continue
			}
			var because uuid.UUID
			if v == &m.version && !m.had(t, f, values[f.Key], lang) {
				because = state.changedBy(m)
			}
			return refuseFieldBecause(because, f, usedProblem)
		}
	}
	// An entry not saved since the field was renamed has its value under a key
	// from Was.
	for _, key := range append([]string{f.Key}, f.Was...) {
		var taken bool
		// @> can use the index on entries.fields; for a list it also matches a
		// longer one, so the equality decides.
		err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM entries WHERE id <> ALL($1) AND type = $2 AND lang = $3
				AND fields @> jsonb_build_object($4::text, $5::jsonb) AND fields -> $4 = $5::jsonb AND ($4 = $6 OR NOT fields ? $6))
			OR EXISTS (SELECT 1 FROM entry_drafts WHERE entry_id <> ALL($1) AND type = $2 AND lang = $3
				AND fields -> $4 = $5::jsonb AND ($4 = $6 OR NOT fields ? $6))`,
			ids, t.Key, lang, key, values[f.Key], f.Key).Scan(&taken)
		if err != nil {
			return err
		}
		if taken {
			return refuseField(f, usedProblem)
		}
	}
	return nil
}

const usedProblem = "is already used by another entry in this language"

// RefreshSearchText rewrites the search text of the entries whose text is not
// what the content model makes of their fields, as after a field became
// admin-only, and purges the search answers cached with the old text. Versions
// stay: what the entries show does not change.
func (s *Store) RefreshSearchText(ctx context.Context) error {
	var searchable []string
	for _, t := range s.model.Manifest().Types {
		if slices.ContainsFunc(t.Fields, func(f model.FieldDef) bool { return f.Searchable }) {
			searchable = append(searchable, t.Key)
		}
	}
	type row struct {
		ID              uuid.UUID
		Type, Status    string
		Fields          json.RawMessage
		Text, AdminText string
	}
	for after := uuid.Nil; ; {
		// A small page, since one entry's fields can take 256 KiB.
		rows, err := s.pool.Query(ctx, `SELECT id, type, status, fields, fields_text, fields_admin_text FROM entries
			WHERE id > $1 AND (type = ANY($2) OR fields_text <> '' OR fields_admin_text <> '') ORDER BY id LIMIT 100`, after, searchable)
		if err != nil {
			return err
		}
		page, err := pgx.CollectRows(rows, pgx.RowToStructByPos[row])
		if err != nil {
			return err
		}
		if len(page) == 0 {
			return nil
		}
		after = page[len(page)-1].ID
		if err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
			var tags []string
			for _, r := range page {
				text, adminText := s.fieldsText(r.Type, r.Fields)
				if text == r.Text && adminText == r.AdminText {
					continue
				}
				// A save since the read has written its own text.
				if _, err := tx.Exec(ctx, `UPDATE entries SET fields_text = $4, fields_admin_text = $5
					WHERE id = $1 AND type = $2 AND fields = $3`, r.ID, r.Type, r.Fields, text, adminText); err != nil {
					return err
				}
				if r.Status == "published" && text != r.Text {
					tags = append(tags, "entry:"+r.ID.String())
				}
			}
			if len(tags) == 0 {
				return nil
			}
			return s.notify.PublicContentChangedTx(ctx, tx, tags, deploy.Change{Kind: deploy.KindPublish, Summary: "Updated search text after a content model change"})
		}); err != nil {
			return err
		}
	}
}

// modelRecordStale is how long the record of the published content model holds
// without a server confirming it, which each one does every minute. A server
// with another model takes it over when it has found it stale in
// abandonedModelLimit calls in a row, so that after a database outage the
// server that kept it has time to confirm it again.
const (
	modelRecordStale    = 3 * time.Minute
	abandonedModelLimit = 3
)

// NoteModelChange makes this store's content model the one the site is published
// under, and records that the site has to be published when it was another. A
// server calls it once at start, so the last one to start decides.
func (s *Store) NoteModelChange(ctx context.Context) error {
	// A new site has nothing cached, so nothing to publish.
	_, err := s.pool.Exec(ctx, `INSERT INTO published_content_model AS m (hash, pending)
		VALUES ($1, EXISTS (SELECT 1 FROM purge_generations))
		ON CONFLICT (id) DO UPDATE SET hash = EXCLUDED.hash, seen_at = now(),
			pending = CASE WHEN m.hash = EXCLUDED.hash THEN m.pending ELSE EXCLUDED.pending END`, s.model.Manifest().ModelHash)
	return err
}

// PublishModelChange confirms the record when it names this store's model, and
// publishes the whole site when that is still to do. Pages and public API
// answers cached before, or built into a static site, can hold a field that is
// admin-only now or an address no type has any more.
//
// It takes over a record no server has confirmed for a while. Without that, an
// older server that restarted during a rolling deployment and then stopped would
// leave a model no server runs, and no static build would run.
func (s *Store) PublishModelChange(ctx context.Context) error {
	hash := s.model.Manifest().ModelHash
	var stale, takeOver bool
	// Outside the transaction, so a failed publication does not make the record
	// of a running server stale.
	confirmed, err := s.pool.Exec(ctx, `UPDATE published_content_model SET seen_at = now() WHERE hash = $1`, hash)
	if err == nil && confirmed.RowsAffected() == 0 {
		if err = s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM published_content_model
			WHERE hash <> $1 AND seen_at < now() - make_interval(secs => $2))`, hash, modelRecordStale.Seconds()).Scan(&stale); stale {
			takeOver = s.abandonedModelReads.Add(1) >= abandonedModelLimit
		}
	}
	if err != nil {
		s.abandonedModelReads.Store(0)
		return err
	}
	if !stale {
		s.abandonedModelReads.Store(0)
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// The row lock makes a second server wait, and then find nothing due.
		due, err := tx.Exec(ctx, `UPDATE published_content_model SET hash = $1, pending = false, seen_at = now()
			WHERE (hash = $1 AND pending) OR ($3 AND hash <> $1 AND seen_at < now() - make_interval(secs => $2))`,
			hash, modelRecordStale.Seconds(), takeOver)
		if err != nil || due.RowsAffected() == 0 {
			return err
		}
		return s.notify.PublicContentChangedTx(ctx, tx, []string{"site"},
			deploy.Change{Kind: deploy.KindPublish, Summary: "Published the site after a content model change"})
	})
	if err == nil && takeOver {
		s.abandonedModelReads.Store(0)
	}
	return err
}

// KeepPublishingModelChange runs PublishModelChange at once and then at every
// interval until ctx ends.
func (s *Store) KeepPublishingModelChange(ctx context.Context, every time.Duration, failed func(error)) {
	for {
		if err := s.PublishModelChange(ctx); err != nil && ctx.Err() == nil {
			failed(err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(every):
		}
	}
}

// SyncMediaFields writes the keys of the model's media fields to the database,
// where the trigger that records which entries use a file reads them, and
// records the uses again for a type whose keys changed. A running save or
// publish can make it give up its locks, and then it tries again.
func (s *Store) SyncMediaFields(ctx context.Context) error {
	for try := 1; ; try++ {
		err := s.syncMediaFields(ctx)
		if try == 5 || !db.IsDeadlock(err) && !db.IsLockTimeout(err) {
			return err
		}
	}
}

func (s *Store) syncMediaFields(ctx context.Context) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		for _, t := range s.model.Manifest().Types {
			keys := []string{}
			for _, f := range t.Fields {
				if f.Kind == model.KindMedia {
					keys = append(append(keys, f.Key), f.Was...)
				}
			}
			var current bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM media_field_keys WHERE type = $1 AND keys = $2)`, t.Key, keys).Scan(&current); err != nil {
				return err
			}
			if current {
				continue
			}
			// A save in progress still records its uses by the old keys, and the
			// refresh below cannot see its entry. So wait for running saves, and
			// hold new ones until the keys are committed.
			if _, err := tx.Exec(ctx, `LOCK TABLE entries, entry_drafts IN SHARE ROW EXCLUSIVE MODE`); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO media_field_keys (type, keys) VALUES ($1, $2)
				ON CONFLICT (type) DO UPDATE SET keys = EXCLUDED.keys`, t.Key, keys); err != nil {
				return err
			}
			for _, refresh := range []string{
				`SELECT media_references_refresh_fields(id, false, type, fields) FROM entries WHERE type = $1 AND fields <> '{}'`,
				`SELECT media_references_refresh_fields(entry_id, true, type, fields) FROM entry_drafts WHERE type = $1 AND fields <> '{}'`,
			} {
				if _, err := tx.Exec(ctx, refresh, t.Key); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// fieldsText is the searchable text of stored custom fields.
func (s *Store) fieldsText(typ string, stored json.RawMessage) (public, adminOnly string) {
	t, _ := s.model.Type(typ)
	values, err := model.ParseValues(stored)
	if err != nil {
		return "", ""
	}
	return t.SearchText(values)
}

// fieldsEqual compares two stored fields objects.
func fieldsEqual(a, b json.RawMessage) bool {
	empty := func(raw json.RawMessage) bool { return len(raw) == 0 || string(raw) == "{}" }
	return empty(a) && empty(b) || jsonEqual(a, b)
}

// changesFields reports whether a save of in would change the focus keyword or
// a custom field that e shows.
func (s *Store) changesFields(in Input, e Entry) bool {
	if in.FocusKeyword != nil && strings.TrimSpace(*in.FocusKeyword) != FocusKeyword(e.fields) {
		return true
	}
	t, changes, err := in.checkFields(s.model)
	if err != nil {
		return true
	}
	stored, err := model.ParseValues(e.fields)
	if err != nil {
		return true
	}
	shown := t.Visible(stored)
	for key, change := range changes {
		if !sameValue(change, shown[key]) {
			return true
		}
	}
	return false
}

// translatableFieldsChanged reports a change to a custom field that each
// language has its own value for.
func (s *Store) translatableFieldsChanged(before, after Entry) bool {
	return !fieldsEqual(s.projectFields(before.Type, before.fields, model.TypeDef.Translatable),
		s.projectFields(after.Type, after.fields, model.TypeDef.Translatable))
}

// applyFoldedTx applies draft, the working draft of e, which just left the
// public site, and returns the content the entry took. An entry scheduled to go
// back takes only a draft that could be published. Any other has to come off the
// site whatever the draft holds, so refused custom fields give way: first to the
// shared values the other languages have, then to all the values the entry had
// on the site. Where even those are refused in the draft's type or language, the
// entry stays in its own. The content then has a revision note that says so.
func (s *Store) applyFoldedTx(ctx context.Context, tx pgx.Tx, e Entry, draft Input, editor *auth.User) (Entry, Input, error) {
	own := e.draftBase(draft, editor)
	own.unattended = true
	shared, onSite := own, own
	shared.follow, onSite.follow = true, true
	onSite.stored, onSite.typ = e.fields, e.Type
	var err error
	if shared.stored, err = s.withSharedOf(draft, e); err != nil {
		return Entry{}, draft, err
	}
	apply := func(tx pgx.Tx, in Input) (Entry, error) {
		// Terms are per language, so the draft's are of no use in another one.
		if in.Lang == draft.Lang {
			if err := applyDraftTermsTx(ctx, tx, e.ID); err != nil {
				return Entry{}, err
			}
		}
		return s.applyTx(ctx, tx, e.ID, in)
	}
	for _, version := range []struct {
		base fieldsBase
		note string
	}{
		{own, ""},
		{shared, "Taken off the site: shared fields kept the value the other languages have"},
		{onSite, "Taken off the site: custom fields kept the values they had there"},
	} {
		in := draft
		if version.note != "" {
			in.RevisionNote = &version.note
		}
		var folded Entry
		err := pgx.BeginFunc(ctx, tx, func(tx pgx.Tx) error {
			err := s.resolveFieldsTx(ctx, tx, &in, version.base)
			if err != nil {
				return err
			}
			if folded, err = apply(tx, in); err != nil {
				return err
			}
			_, err = s.followersTx(ctx, tx, folded, editor)
			return err
		})
		if _, refused := errors.AsType[ValidationError](err); !refused || e.Status == "scheduled" {
			return folded, in, err
		}
	}
	in, note := draft, "Taken off the site: custom fields kept the values they had there"
	if in.Type != e.Type || in.Lang != e.Lang {
		in.Type, in.Slug, in.Lang = e.Type, e.Slug, e.Lang
		note = "Taken off the site: type, language, slug and custom fields stayed as they were there"
	}
	in.RevisionNote, in.fields = &note, e.fields
	folded, err := apply(tx, in)
	return folded, in, err
}

// withSharedOf is draft's custom fields with the shared ones as e has them.
func (s *Store) withSharedOf(draft Input, e Entry) (json.RawMessage, error) {
	carried, err := s.carryFields(e.Type, draft.Type, e.fields)
	if err != nil {
		return nil, err
	}
	onSite, err := model.ParseValues(carried)
	if err != nil {
		return nil, err
	}
	own, err := model.ParseValues(draft.fields)
	if err != nil {
		return nil, err
	}
	t, _ := s.model.Type(draft.Type)
	return t.WithShared(own, onSite).JSON()
}

// restoredFields is r's custom fields as a save that brings them all back to an
// entry of type t: a field r has no value for takes its default or is cleared.
// A required one is left alone instead, since r can only lack it because it is
// older than the field.
func (s *Store) restoredFields(r Revision, t model.TypeDef) (json.RawMessage, error) {
	was, _ := s.model.Type(r.fieldsType)
	own, err := model.ParseValues(r.fields)
	if err != nil {
		return nil, fmt.Errorf("decode revision fields: %w", err)
	}
	raw, err := s.carryFields(r.fieldsType, t.Key, r.fields)
	if err != nil {
		return nil, err
	}
	carried, err := model.ParseValues(raw)
	if err != nil {
		return nil, err
	}
	visible := t.Visible(carried)
	for _, f := range t.Fields {
		switch {
		// Carrying a value from another type fills in that type's default, so
		// the revision's own values are asked too.
		case f.Required && (!was.Holds(own, f.Key) || !t.Holds(carried, f.Key)):
			delete(visible, f.Key)
		case !visible.Has(f.Key):
			visible[f.Key] = json.RawMessage("null")
		}
	}
	return visible.JSON()
}

// importLinksTx prepares an imported entry's links for this site. A reference
// to an entry in the same import follows it to its new id. A file or entry this
// site does not have is left out and named in dropped, or refuses the import
// when the field is required. A reference to an entry of another type refuses
// it always, as in a save. files are the files that count as being here
// although they have no row yet.
func (s *Store) importLinksTx(ctx context.Context, tx pgx.Tx, in *Input, imported map[uuid.UUID]importedEntry, files map[uuid.UUID]bool) (dropped []string, err error) {
	t, changes, err := in.checkFields(s.model)
	if err != nil {
		return nil, err
	}
	for _, f := range t.Fields {
		ids := f.IDs(changes)
		if len(ids) == 0 {
			continue
		}
		kept := make([]string, 0, len(ids))
		var known func(id uuid.UUID) (uuid.UUID, bool)
		switch f.Kind {
		case model.KindMedia:
			found, err := liveMediaTx(ctx, tx, ids)
			if err != nil {
				return nil, err
			}
			known = func(id uuid.UUID) (uuid.UUID, bool) { _, ok := found[id]; return id, ok || files[id] }
		case model.KindReference:
			types, err := entryTypesTx(ctx, tx, ids)
			if err != nil {
				return nil, err
			}
			for _, id := range ids {
				typ, exists := types[id]
				if e, ok := imported[id]; ok {
					typ, exists = e.typ, true
				}
				if exists && typ != f.TargetType {
					return nil, s.refuseTarget(uuid.Nil, f)
				}
			}
			known = func(id uuid.UUID) (uuid.UUID, bool) {
				if e, ok := imported[id]; ok {
					return e.id, true
				}
				_, ok := types[id]
				return id, ok
			}
		default:
			continue
		}
		for _, id := range ids {
			if to, ok := known(id); ok {
				kept = append(kept, to.String())
			}
		}
		if len(kept) < len(ids) && f.Required {
			return nil, refuseField(f, "is required, but this site does not have every file or entry it names")
		}
		if len(kept) < len(ids) {
			dropped = append(dropped, f.Key)
		}
		var value any = kept
		switch {
		case len(kept) == 0:
			value = nil
		case !f.Multiple:
			value = kept[0]
		}
		if changes[f.Key], err = json.Marshal(value); err != nil {
			return nil, err
		}
	}
	in.Fields, err = changes.JSON()
	return dropped, err
}

// importedEntry is the new id and the type of an entry an import creates, and
// its index in the import.
type importedEntry struct {
	id   uuid.UUID
	typ  string
	item int
}

// finishImportTx puts the custom fields of an imported entry through the checks
// every save makes. It runs once all of the import's entries, created, are in,
// since the source of a translation or a linked entry may come later in the
// file.
func (s *Store) finishImportTx(ctx context.Context, tx pgx.Tx, e Entry, created []uuid.UUID) (Entry, error) {
	keyword := FocusKeyword(e.fields)
	fields, err := withFocusKeyword(e.fields, "")
	if err != nil {
		return Entry{}, err
	}
	in := Input{Type: e.Type, Lang: e.Lang, Fields: fields, FocusKeyword: &keyword}
	if err := s.resolveFieldsTx(ctx, tx, &in, fieldsBase{id: e.ID, group: e.TranslationGroup, imported: created}); err != nil {
		return Entry{}, err
	}
	text, adminText := s.fieldsText(e.Type, in.fields)
	if text == "" && adminText == "" && fieldsEqual(in.fields, e.fields) {
		return e, nil
	}
	return ScanEntry(tx.QueryRow(ctx, `UPDATE entries SET fields = $2, fields_text = $3, fields_admin_text = $4
		WHERE id = $1 RETURNING `+EntryCols, e.ID, in.fields, text, adminText))
}
