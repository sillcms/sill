package content_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/model"
	"gocms/api/internal/terms"
	"gocms/api/internal/testdb"
)

// fieldsModel declares the types the custom field tests store: an event with a
// field for each storage rule, a person it links to, and the built-in post.
func fieldsModel(t *testing.T) *model.Model {
	t.Helper()
	declare := func(key string, fields ...model.Field) model.Type {
		return model.Type{Key: key, Label: key, Singular: key, Plural: key + "s", Icon: "box", Search: true, URLPattern: "/" + key + "s/{slug}", ListColumns: []string{"title"}, Fields: fields}
	}
	m, err := model.New(
		declare("post"),
		declare("person"),
		declare("event",
			model.Text("venue").Required().MaxLength(120).Searchable(),
			model.Date("starts_on").NotTranslatable(),
			model.Select("level", model.Option{Value: "low", Label: "Beginner"}, model.Option{Value: "high", Label: "Expert"}).Default("low"),
			model.Text("code").Unique(),
			model.Text("cost_center").AdminOnly().Searchable(),
			model.Media("poster").AllowedMIMETypes("image/*"),
			model.References("speakers", "person"),
		),
	)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

type fieldsFixture struct {
	*content.Store
	pool   *pgxpool.Pool
	notify *testdb.Notifier
	editor *auth.User
}

func newFieldsFixture(t *testing.T) fieldsFixture {
	t.Helper()
	pool := testdb.Open(t)
	notify := &testdb.Notifier{}
	return fieldsFixture{
		Store: content.NewStore(pool, notify).WithModel(fieldsModel(t)), pool: pool, notify: notify,
		editor: &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor},
	}
}

func (f fieldsFixture) german(t *testing.T) {
	t.Helper()
	if _, err := f.pool.Exec(t.Context(), `INSERT INTO languages (code, url_prefix) VALUES ('de', 'de') ON CONFLICT (code) DO NOTHING`); err != nil {
		t.Fatal(err)
	}
}

func event(slug, lang, fields string) content.Input {
	in := validInput(slug, lang)
	in.Type = "event"
	if fields != "" {
		in.Fields = json.RawMessage(fields)
	}
	return in
}

func (f fieldsFixture) create(t *testing.T, in content.Input) content.Entry {
	t.Helper()
	e, err := f.Create(t.Context(), in, f.editor)
	if err != nil {
		t.Fatalf("create %s/%s: %v", in.Type, in.Slug, err)
	}
	return e
}

func (f fieldsFixture) publish(t *testing.T, e content.Entry) content.Entry {
	t.Helper()
	e, err := f.SetStatus(t.Context(), e.ID, "published")
	if err != nil {
		t.Fatalf("publish %s: %v", e.Slug, err)
	}
	return e
}

func (f fieldsFixture) save(t *testing.T, id uuid.UUID, in content.Input) content.Entry {
	t.Helper()
	e, err := f.Save(t.Context(), id, in, f.editor, content.SaveOptions{})
	if err != nil {
		t.Fatalf("save %s: %v", in.Slug, err)
	}
	return e
}

func (f fieldsFixture) media(t *testing.T, mime string) uuid.UUID {
	t.Helper()
	id := uuid.New()
	if _, err := f.pool.Exec(t.Context(), `INSERT INTO media (id, storage_key, filename, mime, size, sha256, status)
		VALUES ($1, $2, 'file', $3, 1, '', 'live')`, id, "fields/"+id.String(), mime); err != nil {
		t.Fatal(err)
	}
	return id
}

func wantFields(t *testing.T, what string, got json.RawMessage, want string) {
	t.Helper()
	if !sameJSONValue(t, got, json.RawMessage(want)) {
		t.Errorf("%s = %s, want %s", what, got, want)
	}
}

func wantRefused(t *testing.T, what string, err error, field, message string) {
	t.Helper()
	var ve content.ValidationError
	if !errors.As(err, &ve) || ve.Field != field || !strings.Contains(ve.Msg, message) {
		t.Errorf("%s error = %#v, want a refusal of %s saying %q", what, err, field, message)
	}
}

func TestCreateChecksFields(t *testing.T) {
	f := newFieldsFixture(t)
	post := f.create(t, validInput("a-post", "en"))
	pdf := f.media(t, "application/pdf")
	for _, tc := range []struct{ name, fields, field, message string }{
		{"no fields at all", "", "fields.venue", "is required"},
		{"required missing", `{"starts_on":"2027-01-31"}`, "fields.venue", "is required"},
		{"too long", `{"venue":"` + strings.Repeat("a", 121) + `"}`, "fields.venue", "at most 120 characters"},
		{"unknown key", `{"venue":"Hall","colour":"red"}`, "fields.colour", `"colour" is not a field`},
		{"outside the options", `{"venue":"Hall","level":"mid"}`, "fields.level", "must be one of the options"},
		{"reference to another type", `{"venue":"Hall","speakers":["` + post.ID.String() + `"]}`, "fields.speakers", "existing person"},
		{"reference to no entry", `{"venue":"Hall","speakers":["` + uuid.NewString() + `"]}`, "fields.speakers", "existing person"},
		{"media that is not there", `{"venue":"Hall","poster":"` + uuid.NewString() + `"}`, "fields.poster", "media library"},
		{"media of another type", `{"venue":"Hall","poster":"` + pdf.String() + `"}`, "fields.poster", "image/*"},
		{"not an object", `["Hall"]`, "fields", "must be an object"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := f.Create(t.Context(), event("refused", "en", tc.fields), f.editor)
			wantRefused(t, "create", err, tc.field, tc.message)
		})
	}
	in := validInput("undeclared", "en")
	in.Type = "recipe"
	_, err := f.Create(t.Context(), in, f.editor)
	wantRefused(t, "undeclared type", err, "type", "must be one of post, person, event")

	person := f.create(t, content.Input{Type: "person", Slug: "ada", Lang: "en", Title: "Ada"})
	poster := f.media(t, "image/png")
	fields := `{"venue":"Hall","starts_on":"2027-01-31","level":"high","speakers":["` + person.ID.String() + `"],"poster":"` + poster.String() + `"}`
	e := f.create(t, event("accepted", "en", fields))
	wantFields(t, "created fields", e.Fields, fields)
	var used int
	if err := f.pool.QueryRow(t.Context(), `SELECT count(*) FROM media_references WHERE media_id = $1 AND slot = 'field'`, poster).Scan(&used); err != nil {
		t.Fatal(err)
	}
	if used != 1 {
		t.Errorf("media_references rows for the poster = %d, want 1", used)
	}
}

func TestFieldsThroughDraftPublishAndRestore(t *testing.T) {
	f := newFieldsFixture(t)
	first := event("lifecycle", "en", `{"venue":"Hall","code":"A1"}`)
	live := f.publish(t, f.create(t, first))
	wantFields(t, "published fields", live.Fields, `{"venue":"Hall","code":"A1","level":"low"}`)

	edit := first
	edit.Title, edit.Fields = "Edited", json.RawMessage(`{"venue":"Barn","level":null}`)
	draft := f.save(t, live.ID, edit)
	wantFields(t, "draft fields", draft.Fields, `{"venue":"Barn","code":"A1","level":null}`)
	if draft.Live == nil {
		t.Fatal("saving a published entry kept no live version")
	}
	wantFields(t, "live fields beside the draft", draft.Live.Fields, `{"venue":"Hall","code":"A1","level":"low"}`)

	published, err := f.PublishDraft(t.Context(), live.ID, draft.Version, f.editor)
	if err != nil {
		t.Fatal(err)
	}
	wantFields(t, "fields after publishing the draft", published.Fields, `{"venue":"Barn","code":"A1","level":null}`)

	// A save that leaves fields out, as every client did before them, keeps them.
	edit.Title, edit.Fields = "Title only", nil
	draft = f.save(t, live.ID, edit)
	wantFields(t, "fields after a save without them", draft.Fields, `{"venue":"Barn","code":"A1","level":null}`)
	if _, err := f.PublishDraft(t.Context(), live.ID, draft.Version, f.editor); err != nil {
		t.Fatal(err)
	}

	revisions, err := f.ListRevisions(t.Context(), live.ID)
	if err != nil {
		t.Fatal(err)
	}
	oldest := revisions[len(revisions)-1]
	rev, err := f.GetRevision(t.Context(), live.ID, oldest.ID)
	if err != nil {
		t.Fatal(err)
	}
	wantFields(t, "revision fields", rev.Fields, `{"venue":"Hall","code":"A1","level":"low"}`)
	restored, err := f.RestoreRevision(t.Context(), live.ID, oldest.ID, f.editor)
	if err != nil {
		t.Fatal(err)
	}
	wantFields(t, "restored fields", restored.Fields, `{"venue":"Hall","code":"A1","level":"low"}`)
}

func TestScheduledDraftCarriesFields(t *testing.T) {
	f := newFieldsFixture(t)
	in := event("due", "en", `{"venue":"Hall"}`)
	live := f.publish(t, f.create(t, in))
	in.Fields = json.RawMessage(`{"venue":"Barn"}`)
	f.save(t, live.ID, in)
	if _, err := f.ScheduleDraft(t.Context(), live.ID, time.Now().Add(time.Hour), f.editor); err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(t.Context(), `UPDATE entry_drafts SET publish_at = now() - interval '1 minute' WHERE entry_id = $1`, live.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.ApplyDueDraft(t.Context(), live.ID); err != nil {
		t.Fatal(err)
	}
	got, err := f.GetForEdit(t.Context(), live.ID)
	if err != nil {
		t.Fatal(err)
	}
	wantFields(t, "fields after the schedule ran", got.Fields, `{"venue":"Barn","level":"low"}`)
	if got.HasDraft {
		t.Error("the applied draft is still there")
	}
}

func TestDuplicateLeavesOutUniqueFields(t *testing.T) {
	f := newFieldsFixture(t)
	e := f.create(t, event("copied", "en", `{"venue":"Hall","code":"A1"}`))
	dup, err := f.Duplicate(t.Context(), e.ID, f.editor)
	if err != nil {
		t.Fatal(err)
	}
	wantFields(t, "copy's fields", dup.Fields, `{"venue":"Hall","level":"low"}`)
}

func TestUniqueField(t *testing.T) {
	f := newFieldsFixture(t)
	f.german(t)
	live := f.publish(t, f.create(t, event("first", "en", `{"venue":"Hall","code":"A1"}`)))
	_, err := f.Create(t.Context(), event("second", "en", `{"venue":"Hall","code":"A1"}`), f.editor)
	wantRefused(t, "same code", err, "fields.code", "already used")
	f.create(t, event("zweite", "de", `{"venue":"Halle","code":"A1"}`))

	// A code that waits in a working draft is taken too, or publishing the
	// draft would fail.
	f.save(t, live.ID, event("first", "en", `{"code":"B2"}`))
	_, err = f.Create(t.Context(), event("third", "en", `{"venue":"Hall","code":"B2"}`), f.editor)
	wantRefused(t, "code in a draft", err, "fields.code", "already used")

	const savers = 6
	errs := make(chan error, savers)
	for i := range savers {
		go func() {
			_, err := f.Create(t.Context(), event("race-"+string(rune('a'+i)), "en", `{"venue":"Hall","code":"RACE"}`), f.editor)
			errs <- err
		}()
	}
	created := 0
	for range savers {
		if err := <-errs; err == nil {
			created++
		} else {
			wantRefused(t, "racing save", err, "fields.code", "already used")
		}
	}
	if created != 1 {
		t.Errorf("%d of %d racing saves stored the same code, want 1", created, savers)
	}
}

func TestSharedFieldsFollowTheSource(t *testing.T) {
	f := newFieldsFixture(t)
	f.german(t)
	source := f.create(t, event("shared", "en", `{"venue":"Hall","starts_on":"2027-01-31"}`))
	in := event("geteilt", "de", `{"venue":"Halle"}`)
	in.TranslationGroup = &source.TranslationGroup
	translation := f.publish(t, f.create(t, in))
	wantFields(t, "new translation", translation.Fields, `{"venue":"Halle","starts_on":"2027-01-31","level":"low"}`)

	in.Fields = json.RawMessage(`{"starts_on":"2027-03-01"}`)
	_, err := f.Save(t.Context(), translation.ID, in, f.editor, content.SaveOptions{})
	wantRefused(t, "shared field on a translation", err, "fields.starts_on", "same in every language")

	change := event("shared", "en", `{"venue":"Barn","starts_on":"2027-02-28"}`)
	contributor := &auth.User{ID: testdb.User(t, f.pool, "contributor"), Role: auth.RoleContributor}
	if _, err := f.pool.Exec(t.Context(), `UPDATE entries SET author_id = $2 WHERE id = $1`, source.ID, contributor.ID); err != nil {
		t.Fatal(err)
	}
	_, err = f.Save(t.Context(), source.ID, change, contributor, content.SaveOptions{})
	wantRefused(t, "contributor's change to a live translation", err, "fields.starts_on", "may publish that translation")

	f.notify.Reset()
	f.save(t, source.ID, change)
	got, err := f.GetForEdit(t.Context(), translation.ID)
	if err != nil {
		t.Fatal(err)
	}
	wantFields(t, "translation after the source changed", got.Fields, `{"venue":"Halle","starts_on":"2027-02-28","level":"low"}`)
	if len(f.notify.Calls()) != 1 {
		t.Errorf("the deploy notifier ran %d times, want 1 for the live translation", len(f.notify.Calls()))
	}

	if _, err := f.pool.Exec(t.Context(), `INSERT INTO site_settings (id, require_approval) VALUES (true, true)
		ON CONFLICT (id) DO UPDATE SET require_approval = true`); err != nil {
		t.Fatal(err)
	}
	change.Fields = json.RawMessage(`{"starts_on":"2027-06-01"}`)
	_, err = f.Save(t.Context(), source.ID, change, f.editor, content.SaveOptions{})
	wantRefused(t, "change past the required approval", err, "fields.starts_on", "requires approval")
}

func TestSharedFieldsOfALiveSourceWaitForPublish(t *testing.T) {
	f := newFieldsFixture(t)
	f.german(t)
	source := f.publish(t, f.create(t, event("live-source", "en", `{"venue":"Hall","starts_on":"2027-01-31"}`)))
	in := event("live-quelle", "de", `{"venue":"Halle"}`)
	in.TranslationGroup = &source.TranslationGroup
	translation := f.publish(t, f.create(t, in))

	draft := f.save(t, source.ID, event("live-source", "en", `{"starts_on":"2027-02-28"}`))
	get := func() json.RawMessage {
		e, err := f.Get(t.Context(), translation.ID)
		if err != nil {
			t.Fatal(err)
		}
		return e.Fields
	}
	wantFields(t, "translation while the change is a draft", get(), `{"venue":"Halle","starts_on":"2027-01-31","level":"low"}`)
	if _, err := f.PublishDraft(t.Context(), source.ID, draft.Version, f.editor); err != nil {
		t.Fatal(err)
	}
	wantFields(t, "translation after the draft is published", get(), `{"venue":"Halle","starts_on":"2027-02-28","level":"low"}`)
}

func TestTranslationStatusNamesUntranslatedFields(t *testing.T) {
	f := newFieldsFixture(t)
	f.german(t)
	source := f.create(t, event("status-source", "en", `{"venue":"Hall","code":"A1","starts_on":"2027-01-31"}`))
	in := event("status-ziel", "de", `{"venue":"Halle"}`)
	in.TranslationGroup = &source.TranslationGroup
	f.create(t, in)
	list, err := f.TranslationStatuses(t.Context(), source.TranslationGroup)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, p := range list {
		if p.EntryID != nil {
			got[p.Lang] = strings.Join(p.UntranslatedFields, ",")
		}
	}
	if want := map[string]string{"en": "", "de": "code"}; !maps.Equal(got, want) {
		t.Errorf("untranslated fields by language = %v, want %v", got, want)
	}
}

func TestFieldsInSearch(t *testing.T) {
	f := newFieldsFixture(t)
	e := f.publish(t, f.create(t, event("searched", "en", `{"venue":"Zanzibar","cost_center":"Quixotic"}`)))
	for word, wantPublic := range map[string]int{"Zanzibar": 1, "Quixotic": 0} {
		admin, err := f.SearchEntries(t.Context(), content.SearchQuery{Query: word, Lang: "en", Limit: 10})
		if err != nil {
			t.Fatal(err)
		}
		if len(admin) != 1 || admin[0].ID != e.ID {
			t.Errorf("admin search for %s = %+v, want the event", word, admin)
		}
		public, err := f.SearchPublished(t.Context(), "en", word, 10)
		if err != nil {
			t.Fatal(err)
		}
		if len(public) != wantPublic {
			t.Errorf("public search for %s = %d hits, want %d", word, len(public), wantPublic)
		}
	}
}

func TestExportImportRoundTripsFields(t *testing.T) {
	f := newFieldsFixture(t)
	person := f.create(t, content.Input{Type: "person", Slug: "ada", Lang: "en", Title: "Ada"})
	poster := f.media(t, "image/png")
	f.create(t, event("round", "en", `{"venue":"Hall","starts_on":"2027-01-31","level":null,"poster":"`+poster.String()+`","speakers":["`+person.ID.String()+`"]}`))
	var out bytes.Buffer
	if _, err := f.ExportJSONL(t.Context(), "", &out, func(content.Entry) bool { return true }, func(int) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(t.Context(), `DELETE FROM entries`); err != nil {
		t.Fatal(err)
	}
	var items []content.ImportEntry
	for line := range strings.Lines(out.String()) {
		var e content.Entry
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			t.Fatal(err)
		}
		in := content.Input{Type: e.Type, Slug: e.Slug, Lang: e.Lang, Title: e.Title, Body: e.Body, SEO: e.SEO, Fields: e.Fields}
		// The person comes last, so its new id must be known before the event is stored.
		items = append([]content.ImportEntry{{Input: in, SourceID: e.ID}}, items...)
	}
	lost := event("lost", "en", `{"venue":"Hall","poster":"`+uuid.NewString()+`"}`)
	dropped, err := f.ImportEntries(t.Context(), append(items, content.ImportEntry{Input: lost}))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(dropped, ",") != "event/en/lost fields.poster" {
		t.Errorf("dropped = %v, want the poster of the lost event", dropped)
	}
	list, err := f.ListAll(t.Context(), content.ListFilter{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	bySlug := map[string]content.Entry{}
	for _, e := range list {
		bySlug[e.Slug] = e
	}
	if bySlug["ada"].ID == person.ID {
		t.Fatal("the imported person kept its id, so the link proves nothing")
	}
	wantFields(t, "imported fields", bySlug["round"].Fields, `{"venue":"Hall","starts_on":"2027-01-31","level":null,"poster":"`+
		poster.String()+`","speakers":["`+bySlug["ada"].ID.String()+`"]}`)
	wantFields(t, "fields without the lost link", bySlug["lost"].Fields, `{"venue":"Hall","level":"low"}`)
}

func TestForReaderHidesAdminOnlyFields(t *testing.T) {
	f := newFieldsFixture(t)
	in := event("hidden", "en", `{"venue":"Hall","cost_center":"C-7"}`)
	live := f.publish(t, f.create(t, in))
	in.Fields = json.RawMessage(`{"venue":"Barn","cost_center":"C-8"}`)
	draft := f.save(t, live.ID, in)
	wantFields(t, "fields for an editor", draft.ForReader(f.editor).Fields, `{"venue":"Barn","cost_center":"C-8","level":"low"}`)
	writeOnly := &auth.User{ID: f.editor.ID, Role: auth.RoleEditor, Scopes: map[auth.Capability]bool{auth.CapEntriesCreate: true}}
	seen := draft.ForReader(writeOnly)
	wantFields(t, "fields for a write-only token", seen.Fields, `{"venue":"Barn","level":"low"}`)
	wantFields(t, "live fields for a write-only token", seen.Live.Fields, `{"venue":"Hall","level":"low"}`)
}

// declaring is f with an event type of these fields, on the same database.
func (f fieldsFixture) declaring(t *testing.T, fields ...model.Field) fieldsFixture {
	t.Helper()
	declare := func(key string, fields ...model.Field) model.Type {
		return model.Type{Key: key, Label: key, Singular: key, Plural: key + "s", Icon: "box", Search: true, URLPattern: "/" + key + "s/{slug}", ListColumns: []string{"title"}, Fields: fields}
	}
	m, err := model.New(declare("event", fields...), declare("person"))
	if err != nil {
		t.Fatal(err)
	}
	f.Store = content.NewStore(f.pool, f.notify).WithModel(m)
	return f
}

func (f fieldsFixture) wantPublicHits(t *testing.T, word string, want int) {
	t.Helper()
	hits, err := f.SearchPublished(t.Context(), "en", word, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != want {
		t.Errorf("public search for %s = %+v, want %d hits", word, hits, want)
	}
	for _, hit := range hits {
		if strings.Contains(hit.Excerpt, "Zanzibar") {
			t.Errorf("public search for %s shows the hidden value: %q", word, hit.Excerpt)
		}
	}
}

func TestPublicSearchFollowsTheModel(t *testing.T) {
	for name, tc := range map[string]struct {
		after     []model.Field
		adminHits int
	}{
		"admin-only now": {[]model.Field{model.Text("venue").Searchable().AdminOnly()}, 1},
		"gone now":       {nil, 0},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFieldsFixture(t)
			before, after := f.declaring(t, model.Text("venue").Searchable()), f.declaring(t, tc.after...)
			in := event("moved", "en", `{"venue":"Zanzibar"}`)
			in.Title = "Gathering"
			live := before.publish(t, before.create(t, in))
			in.Slug = "waiting"
			before.create(t, in)

			after.wantPublicHits(t, "Zanzibar", 0)
			after.wantPublicHits(t, "Gathering", 0)
			f.notify.Reset()
			// The second run finds nothing left to change.
			for range 2 {
				if err := after.RefreshSearchText(t.Context()); err != nil {
					t.Fatal(err)
				}
			}
			// Cached search answers may still hold the value, so it takes a purge.
			if want := []string{"entry:" + live.ID.String()}; !slices.Equal(f.notify.Tags(), want) || len(f.notify.Calls()) != 1 {
				t.Errorf("purged tags = %v, want %v once", f.notify.Calls(), want)
			}
			after.wantPublicHits(t, "Zanzibar", 0)
			after.wantPublicHits(t, "Gathering", 1)
			admin, err := after.SearchEntries(t.Context(), content.SearchQuery{Query: "Zanzibar", Lang: "en", Limit: 10})
			if err != nil {
				t.Fatal(err)
			}
			if len(admin) != 2*tc.adminHits {
				t.Errorf("admin search for the value = %d hits, want %d", len(admin), 2*tc.adminHits)
			}
		})
	}
}

func TestPublicSearchFillsTheLimitPastOutdatedHits(t *testing.T) {
	f := newFieldsFixture(t)
	before, after := f.declaring(t, model.Text("venue").Searchable()), f.declaring(t)
	for _, slug := range []string{"outdated-1", "outdated-2", "outdated-3", "outdated-4"} {
		in := event(slug, "en", `{"venue":"Zanzibar"}`)
		in.Title = "Gathering"
		before.publish(t, before.create(t, in))
	}
	for _, slug := range []string{"second", "first"} {
		in := event(slug, "en", "")
		in.Body = json.RawMessage(`[{"_type":"block","children":[{"_type":"span","text":"Gathering"}]}]`)
		after.publish(t, after.create(t, in))
	}
	for _, tc := range []struct {
		limit int
		want  string
	}{{1, "first"}, {2, "first second"}, {3, "first second"}, {10, "first second"}} {
		hits, err := after.SearchPublished(t.Context(), "en", "Gathering", tc.limit)
		if err != nil {
			t.Fatal(err)
		}
		var slugs []string
		for _, hit := range hits {
			slugs = append(slugs, hit.Slug)
		}
		if got := strings.Join(slugs, " "); got != tc.want {
			t.Errorf("public search with limit %d = %q, want %q", tc.limit, got, tc.want)
		}
	}
}

func TestPublicSearchHonoursTheTypeSearchToggle(t *testing.T) {
	pool := testdb.Open(t)
	notify := &testdb.Notifier{}
	declare := func(search bool) model.Type {
		return model.Type{
			Key: "event", Label: "Events", Singular: "event", Plural: "events", Icon: "calendar", Search: search, URLPattern: "/events/{slug}",
			ListColumns: []string{"title"}, Fields: []model.Field{model.Text("venue").Searchable()},
		}
	}
	off, err := model.New(declare(false))
	if err != nil {
		t.Fatal(err)
	}
	store := content.NewStore(pool, notify).WithModel(off)
	editor := &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor}
	entry, err := store.Create(t.Context(), event("unsearched", "en", `{"venue":"Zanzibar"}`), editor)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, err := store.SetStatus(t.Context(), entry.ID, "published"); err != nil {
		t.Fatalf("publish: %v", err)
	}
	hits, err := store.SearchPublished(t.Context(), "en", "Zanzibar", 10)
	if err != nil {
		t.Fatalf("public search: %v", err)
	}
	if len(hits) != 0 {
		t.Fatalf("public search hits = %#v, want none for a type with Search off", hits)
	}
}

// PostgreSQL stores 1e3 as 1000; the search check must not take that for text
// of another model.
func TestPublicSearchFindsNumbers(t *testing.T) {
	f := newFieldsFixture(t).declaring(t, model.Number("seats").Searchable())
	f.publish(t, f.create(t, event("seats", "en", `{"seats":1e3}`)))
	f.wantPublicHits(t, "1000", 1)
}

func (f fieldsFixture) importRefused(t *testing.T, what, field, message string, inputs ...content.Input) {
	t.Helper()
	var items []content.ImportEntry
	for _, in := range inputs {
		items = append(items, content.ImportEntry{Input: in, Status: "published"})
	}
	_, err := f.ImportEntries(t.Context(), items)
	wantRefused(t, what, err, field, message)
}

func TestImportChecksLinksLikeASave(t *testing.T) {
	f := newFieldsFixture(t).declaring(t, model.Media("poster").AllowedMIMETypes("image/*"), model.References("speakers", "person").Required())
	person := f.create(t, content.Input{Type: "person", Slug: "ada", Lang: "en", Title: "Ada"}).ID.String()
	pdf := f.media(t, "application/pdf").String()
	f.importRefused(t, "PDF in an image field", "fields.poster", "file of type image/*",
		event("pdf", "en", `{"speakers":["`+person+`"],"poster":"`+pdf+`"}`))
	f.importRefused(t, "required list with a missing entry", "fields.speakers", "does not have every",
		event("partial", "en", `{"speakers":["`+person+`","`+uuid.NewString()+`"]}`))
}

func TestImportRefusesLinkToAnotherType(t *testing.T) {
	f := newFieldsFixture(t).declaring(t, model.Reference("speaker", "person"))
	here := f.create(t, event("here", "en", ""))
	source := uuid.New()
	for name, items := range map[string][]content.ImportEntry{
		"entry on this site": {{Input: event("linked-here", "en", `{"speaker":"`+here.ID.String()+`"}`)}},
		"entry in the import": {{Input: event("linked", "en", `{"speaker":"`+source.String()+`"}`)},
			{Input: event("target", "en", ""), SourceID: source}},
	} {
		_, err := f.ImportEntries(t.Context(), items)
		wantRefused(t, "link to an event, "+name, err, "fields.speaker", "existing person")
	}
}

func TestImportRefusesRepeatedSourceID(t *testing.T) {
	f := newFieldsFixture(t).declaring(t, model.Reference("speaker", "person"))
	source := uuid.New()
	person := func(slug string) content.ImportEntry {
		return content.ImportEntry{Input: content.Input{Type: "person", Slug: slug, Lang: "en", Title: slug}, SourceID: source}
	}
	_, err := f.ImportEntries(t.Context(), []content.ImportEntry{person("ada"), person("grace"),
		{Input: event("linked", "en", `{"speaker":"`+source.String()+`"}`)}})
	wantRefused(t, "two entries with one id", err, "id", "entry 1")
}

func TestImportKeepsSharedFieldsEqual(t *testing.T) {
	f := newFieldsFixture(t).declaring(t, model.Text("code").Unique().NotTranslatable(), model.Select("level",
		model.Option{Value: "low", Label: "Low"}, model.Option{Value: "high", Label: "High"}).Default("low").NotTranslatable())
	f.german(t)
	in := func(slug, lang, fields string, group uuid.UUID) content.Input {
		in := event(slug, lang, fields)
		in.TranslationGroup = &group
		return in
	}
	source := f.create(t, event("source", "en", `{"code":"A","level":"high"}`))
	f.create(t, event("other", "de", `{"code":"A"}`))
	f.importRefused(t, "translation with its own shared value", "fields.code", "same in every language",
		in("quelle", "de", `{"code":"B"}`, source.TranslationGroup))
	f.importRefused(t, "translation with the default its source left", "fields.level", "same in every language",
		in("quelle", "de", `{"level":"low"}`, source.TranslationGroup))
	f.importRefused(t, "translation that clears a value its source has", "fields.level", "same in every language",
		in("quelle", "de", `{"level":null}`, source.TranslationGroup))
	f.importRefused(t, "shared value another entry has", "fields.code", "already used",
		in("quelle", "de", `{}`, source.TranslationGroup))

	german := f.create(t, event("nur-deutsch", "de", `{"code":"C"}`))
	f.importRefused(t, "source that differs from the entry already here", "fields.code", "same in every language",
		in("english", "en", `{"code":"D"}`, german.TranslationGroup))
	f.importRefused(t, "two languages that differ in one file", "fields.code", "same in every language",
		in("neu", "de", `{"code":"E"}`, uuid.UUID{1}), in("new", "en", `{"code":"F"}`, uuid.UUID{1}))

	if _, err := f.ImportEntries(t.Context(), []content.ImportEntry{{Input: in("english", "en", `{}`, german.TranslationGroup)}}); err != nil {
		t.Fatal(err)
	}
	wantFields(t, "imported source without a value", f.stored(t, "english"), `{"code":"C","level":"low"}`)
	wantFields(t, "entry that was here first", f.stored(t, "nur-deutsch"), `{"code":"C","level":"low"}`)
}

// A working draft can wait in another language than its live entry, and its
// shared value has to be free there.
func TestSharedUniqueFieldIsCheckedInTheDraftsLanguage(t *testing.T) {
	f := newFieldsFixture(t).declaring(t, model.Text("code").Unique().NotTranslatable())
	f.german(t)
	if _, err := f.pool.Exec(t.Context(), `INSERT INTO languages (code, url_prefix) VALUES ('fr', 'fr') ON CONFLICT (code) DO NOTHING`); err != nil {
		t.Fatal(err)
	}
	source := f.create(t, event("source", "en", `{"code":"A"}`))
	in := event("quelle", "de", "")
	in.TranslationGroup = &source.TranslationGroup
	translation := f.publish(t, f.create(t, in))
	in.Lang = "fr"
	f.save(t, translation.ID, in)
	f.create(t, event("autre", "fr", `{"code":"B"}`))
	f.create(t, event("andere", "de", `{"code":"C"}`))

	for code, lang := range map[string]string{"B": "the draft's", "C": "the live entry's"} {
		_, err := f.Save(t.Context(), source.ID, event("source", "en", `{"code":"`+code+`"}`), f.editor, content.SaveOptions{})
		wantRefused(t, "shared code taken in "+lang+" language", err, "fields.code", "already used")
	}
	f.save(t, source.ID, event("source", "en", `{"code":"D"}`))
	draft, err := f.GetForEdit(t.Context(), translation.ID)
	if err != nil {
		t.Fatal(err)
	}
	wantFields(t, "draft after a free code", draft.Fields, `{"code":"D"}`)
}

func TestSharedFieldsKeepTranslationsUnderTheLimit(t *testing.T) {
	f := newFieldsFixture(t).declaring(t, model.Textarea("notes"), model.Textarea("terms").NotTranslatable())
	f.german(t)
	source := f.create(t, event("big", "en", `{"notes":"short"}`))
	in := event("gross", "de", `{"notes":"`+strings.Repeat("a", 200<<10)+`"}`)
	in.TranslationGroup = &source.TranslationGroup
	f.create(t, in)
	terms := `{"terms":"` + strings.Repeat("b", 100<<10) + `"}`
	_, err := f.Save(t.Context(), source.ID, event("big", "en", terms), f.editor, content.SaveOptions{})
	wantRefused(t, "shared value too large for the translation", err, "fields.terms", "more than 256 KiB")

	// The limit counts the translation's working draft as well.
	live := f.create(t, event("big-live", "en", `{"notes":"short"}`))
	in = event("gross-live", "de", `{"notes":"kurz"}`)
	in.TranslationGroup = &live.TranslationGroup
	translation := f.publish(t, f.create(t, in))
	in.Fields = json.RawMessage(`{"notes":"` + strings.Repeat("a", 200<<10) + `"}`)
	f.save(t, translation.ID, in)
	_, err = f.Save(t.Context(), live.ID, event("big-live", "en", terms), f.editor, content.SaveOptions{})
	wantRefused(t, "shared value too large for the translation's draft", err, "fields.terms", "more than 256 KiB")
}

// hidingModel declares "event", whose tier only the admin shows, "talk", which
// shows its own tier to everyone, and "post" without fields.
func (f fieldsFixture) hidingModel(t *testing.T) fieldsFixture {
	t.Helper()
	declare := func(key string, fields ...model.Field) model.Type {
		return model.Type{Key: key, Label: key, Singular: key, Plural: key + "s", Icon: "box", ListColumns: []string{"title"}, Fields: fields}
	}
	m, err := model.New(declare("post"),
		declare("event", model.Text("venue").Searchable(), model.Text("tier").Searchable().AdminOnly()),
		declare("talk", model.Text("venue").Searchable(), model.Text("tier").Searchable()),
	)
	if err != nil {
		t.Fatal(err)
	}
	f.Store = content.NewStore(f.pool, f.notify).WithModel(m)
	return f
}

func TestTypeChangeLeavesHiddenValuesBehind(t *testing.T) {
	as := func(typ, fields string) content.Input {
		in := event("moving", "en", fields)
		in.Type = typ
		return in
	}
	for _, live := range []bool{false, true} {
		for _, tc := range []struct {
			name, want string
			through    []string
		}{
			{"to a type that shows the field", `{"venue":"Hall"}`, []string{"talk"}},
			{"through a type without fields", `{}`, []string{"post", "talk"}},
		} {
			t.Run(fmt.Sprintf("%s, live %t", tc.name, live), func(t *testing.T) {
				f := newFieldsFixture(t).hidingModel(t)
				e := f.create(t, as("event", `{"venue":"Hall","tier":"Zanzibar"}`))
				if live {
					e = f.publish(t, e)
				}
				for _, typ := range tc.through {
					e = f.save(t, e.ID, as(typ, ""))
				}
				wantFields(t, "fields after the type change", e.Fields, tc.want)
				if live {
					if _, err := f.PublishDraft(t.Context(), e.ID, e.Version, f.editor); err != nil {
						t.Fatal(err)
					}
				} else {
					f.publish(t, e)
				}
				f.wantPublicHits(t, "Zanzibar", 0)
			})
		}
	}
}

func TestRestoreLeavesHiddenValuesOfAnotherTypeBehind(t *testing.T) {
	f := newFieldsFixture(t).hidingModel(t)
	in := event("restored", "en", `{"venue":"Hall","tier":"Zanzibar"}`)
	e := f.create(t, in)
	restoreOldest := func() content.Entry {
		t.Helper()
		revisions, err := f.ListRevisions(t.Context(), e.ID)
		if err != nil {
			t.Fatal(err)
		}
		oldest := revisions[len(revisions)-1].ID
		rev, err := f.GetRevision(t.Context(), e.ID, oldest)
		if err != nil {
			t.Fatal(err)
		}
		restored, err := f.RestoreRevision(t.Context(), e.ID, oldest, f.editor)
		if err != nil {
			t.Fatal(err)
		}
		wantFields(t, "revision beside what restoring it gave", rev.Fields, string(restored.Fields))
		return restored
	}
	// The cleared tier leaves the revision as the only place that has it.
	in.Type, in.Fields = "talk", json.RawMessage(`{"venue":"Barn","tier":null}`)
	f.save(t, e.ID, in)
	wantFields(t, "event restored as a talk", restoreOldest().Fields, `{"venue":"Hall"}`)

	in.Type, in.Fields = "event", nil
	f.save(t, e.ID, in)
	wantFields(t, "event restored as an event", restoreOldest().Fields, `{"venue":"Hall","tier":"Zanzibar"}`)
}

// A revision from before a required field existed shows the field's default, but
// has no value to bring back.
func TestRestoreKeepsRequiredFieldTheRevisionLacks(t *testing.T) {
	low, high := model.Option{Value: "low", Label: "Low"}, model.Option{Value: "high", Label: "High"}
	declare := func(key string, fields ...model.Field) model.Type {
		return model.Type{Key: key, Label: key, Singular: key, Plural: key + "s", Icon: "box", ListColumns: []string{"title"}, Fields: fields}
	}
	level := func() *model.SelectField { return model.Select("level", low, high).Default("low") }
	for name, tc := range map[string]struct {
		revisionType string
		field        *model.SelectField
		want         string
	}{
		"required":                       {"event", level().Required(), `{"venue":"Hall","level":"high"}`},
		"required, from another type":    {"talk", level().Required(), `{"venue":"Hall","level":"high"}`},
		"optional, so its default comes": {"event", level(), `{"venue":"Hall","level":"low"}`},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFieldsFixture(t)
			with := func(types ...model.Type) fieldsFixture {
				m, err := model.New(types...)
				if err != nil {
					t.Fatal(err)
				}
				out := f
				out.Store = content.NewStore(f.pool, f.notify).WithModel(m)
				return out
			}
			before := with(declare("event", model.Text("venue")), declare("talk", model.Text("venue")))
			after := with(declare("event", model.Text("venue"), tc.field), declare("talk", model.Text("venue"), level()))
			in := event("older", "en", `{"venue":"Hall"}`)
			in.Type = tc.revisionType
			e := before.create(t, in)
			in.Type, in.Fields = "event", json.RawMessage(`{"venue":"Barn","level":"high"}`)
			after.save(t, e.ID, in)
			revisions, err := after.ListRevisions(t.Context(), e.ID)
			if err != nil {
				t.Fatal(err)
			}
			restored, err := after.RestoreRevision(t.Context(), e.ID, revisions[len(revisions)-1].ID, f.editor)
			if err != nil {
				t.Fatal(err)
			}
			wantFields(t, "restored fields", restored.Fields, tc.want)
		})
	}
}

func TestRefusalDoesNotQuoteAStoredValue(t *testing.T) {
	f := newFieldsFixture(t)
	gold, silver := model.Option{Value: "Zanzibar", Label: "Gold"}, model.Option{Value: "silver", Label: "Silver"}
	before := f.declaring(t, model.Select("tier", gold, silver).AdminOnly(), model.Multiselect("tiers", gold, silver).AdminOnly())
	for field, fields := range map[string][]model.Field{
		"tier":  {model.Select("tier", silver).AdminOnly()},
		"tiers": {model.Multiselect("tiers", silver).AdminOnly()},
	} {
		in := event("quoted-"+field, "en", `{"tier":"Zanzibar","tiers":["Zanzibar"]}`)
		e := before.create(t, in)
		in.Fields = nil
		_, err := f.declaring(t, fields...).Save(t.Context(), e.ID, in, f.editor, content.SaveOptions{})
		wantRefused(t, "stored option that is gone", err, "fields."+field, "one of the options")
		if err != nil && strings.Contains(err.Error(), "Zanzibar") {
			t.Errorf("refusal of %s quotes the stored value: %v", field, err)
		}
	}
}

func TestAdminOnlyFieldNeedsReadAccess(t *testing.T) {
	f := newFieldsFixture(t).declaring(t, model.Text("code").Unique().AdminOnly(), model.Text("budget").NotTranslatable().AdminOnly())
	f.german(t)
	writer := &auth.User{ID: f.editor.ID, Role: auth.RoleEditor, Scopes: map[auth.Capability]bool{auth.CapEntriesCreate: true, auth.CapEntriesEditAny: true}}
	source := f.create(t, event("source", "en", `{"code":"right","budget":"right"}`))
	in := event("quelle", "de", "")
	in.TranslationGroup = &source.TranslationGroup
	translation := f.create(t, in)
	for _, guess := range []string{"right", "wrong"} {
		_, err := f.Create(t.Context(), event("guess-"+guess, "en", `{"code":"`+guess+`"}`), writer)
		wantRefused(t, "unique value "+guess, err, "fields.code", "entries:read")
		in.Fields = json.RawMessage(`{"budget":"` + guess + `"}`)
		_, err = f.Save(t.Context(), translation.ID, in, writer, content.SaveOptions{})
		wantRefused(t, "shared value "+guess, err, "fields.budget", "entries:read")
	}

	in = event("source", "en", "")
	in.Title = "Renamed"
	if _, err := f.Save(t.Context(), source.ID, in, writer, content.SaveOptions{}); err != nil {
		t.Errorf("save without admin-only fields = %v, want it accepted", err)
	}
	revisions, err := f.ListRevisions(t.Context(), source.ID)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := f.RestoreRevision(t.Context(), source.ID, revisions[0].ID, writer)
	if err != nil {
		t.Fatalf("restore, which sends no values = %v, want it accepted", err)
	}
	wantFields(t, "restored fields", restored.Fields, `{"code":"right","budget":"right"}`)
}

// A type change that drops an admin-only field clears it, which such a caller
// may not do by sending null either.
func TestTypeChangeThatDropsAdminOnlyFieldNeedsReadAccess(t *testing.T) {
	f := newFieldsFixture(t).hidingModel(t)
	writer := &auth.User{ID: f.editor.ID, Role: auth.RoleEditor, Scopes: map[auth.Capability]bool{auth.CapEntriesEditAny: true}}
	for _, live := range []bool{false, true} {
		in := event(fmt.Sprintf("kept-%t", live), "en", `{"venue":"Hall","tier":"gold"}`)
		e := f.create(t, in)
		if live {
			e = f.publish(t, e)
		}
		in.Fields = nil
		for _, typ := range []string{"post", "talk"} {
			in.Type = typ
			_, err := f.Save(t.Context(), e.ID, in, writer, content.SaveOptions{Autosave: true})
			wantRefused(t, "change to "+typ, err, "type", "entries:read")
		}
		// The refusal must not tell whether the field has a value.
		in.Type, in.Slug = "event", in.Slug+"-empty"
		empty := f.create(t, in)
		in.Type = "talk"
		_, err := f.Save(t.Context(), empty.ID, in, writer, content.SaveOptions{})
		wantRefused(t, "change of an entry without a value", err, "type", "entries:read")
		if e, err = f.Save(t.Context(), empty.ID, in, f.editor, content.SaveOptions{}); err != nil || e.Type != "talk" {
			t.Errorf("change by an editor who may read = %s, %v, want a talk", e.Type, err)
		}
	}
}

// The values of a public field would become those of an admin-only one, so such
// a caller could set it, or try a guess against a shared or unique value.
func TestTypeChangeThatMakesAFieldAdminOnlyNeedsReadAccess(t *testing.T) {
	f := newFieldsFixture(t).hidingModel(t)
	writer := &auth.User{ID: f.editor.ID, Role: auth.RoleEditor, Scopes: map[auth.Capability]bool{auth.CapEntriesEditAny: true}}
	for _, fields := range []string{`{"tier":"guess"}`, `{}`} {
		in := event("talk-"+uuid.NewString()[:8], "en", fields)
		in.Type = "talk"
		e := f.create(t, in)
		in.Type, in.Fields = "event", nil
		_, err := f.Save(t.Context(), e.ID, in, writer, content.SaveOptions{})
		wantRefused(t, "change with "+fields, err, "type", "entries:read")
		if got := f.save(t, e.ID, in); got.Type != "event" {
			t.Errorf("change by an editor who may read = %s, want an event", got.Type)
		}
	}
}

// A new source shares its values with the entry in the trash. A caller who may
// not read entries cannot clear the trashed one's admin-only value that way, nor
// with a draft that was there before the other entry.
func TestAdminOnlyValuesInTheTrashStay(t *testing.T) {
	writer := func(f fieldsFixture) *auth.User {
		return &auth.User{ID: f.editor.ID, Role: auth.RoleEditor, Scopes: map[auth.Capability]bool{
			auth.CapEntriesCreate: true, auth.CapEntriesEditAny: true, auth.CapEntriesPublishAny: true}}
	}
	for name, write := range map[string]func(t *testing.T, f fieldsFixture, trash func(group *uuid.UUID) content.Entry){
		"new entry": func(t *testing.T, f fieldsFixture, trash func(*uuid.UUID) content.Entry) {
			in := event("english", "en", "")
			trashed := trash(nil)
			in.TranslationGroup = &trashed.TranslationGroup
			_, err := f.Create(t.Context(), in, writer(f))
			wantRefused(t, "new entry", err, "type", "entries:read")
		},
		"new type": func(t *testing.T, f fieldsFixture, trash func(*uuid.UUID) content.Entry) {
			in := event("english", "en", "")
			in.Type = "person"
			e := f.create(t, in)
			trash(&e.TranslationGroup)
			in.Type = "event"
			_, err := f.Save(t.Context(), e.ID, in, writer(f), content.SaveOptions{})
			wantRefused(t, "new type", err, "type", "entries:read")
		},
		"earlier draft": func(t *testing.T, f fieldsFixture, trash func(*uuid.UUID) content.Entry) {
			in := event("english", "en", "")
			in.Type = "person"
			e := f.publish(t, f.create(t, in))
			in.Type = "event"
			saved, err := f.Save(t.Context(), e.ID, in, writer(f), content.SaveOptions{})
			if err != nil {
				t.Fatal(err)
			}
			trash(&e.TranslationGroup)
			_, err = f.PublishDraft(t.Context(), e.ID, saved.Version, writer(f))
			wantRefused(t, "publish", err, "type", "entries:read")
			off, err := f.SetStatusAs(t.Context(), e.ID, "draft", nil, writer(f))
			if err != nil || off.Type != "person" {
				t.Errorf("taken off the site as %s, %v, want it to stay a person", off.Type, err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFieldsFixture(t).declaring(t, model.Text("budget").NotTranslatable().AdminOnly())
			f.german(t)
			var trashed content.Entry
			write(t, f, func(group *uuid.UUID) content.Entry {
				in := event("deutsch", "de", `{"budget":"secret"}`)
				in.TranslationGroup = group
				trashed = f.create(t, in)
				if _, err := f.SetStatusAs(t.Context(), trashed.ID, "trash", nil, f.editor); err != nil {
					t.Fatal(err)
				}
				return trashed
			})
			got, err := f.Get(t.Context(), trashed.ID)
			if err != nil {
				t.Fatal(err)
			}
			wantFields(t, "fields in the trash", got.Fields, `{"budget":"secret"}`)
		})
	}
}

// An entry that takes the type of a translation gets the values that they share,
// and loses its own.
func TestTakingTheTypeOfATranslationKeepsAdminOnlyValues(t *testing.T) {
	setup := func(t *testing.T) (fieldsFixture, *auth.User) {
		f := newFieldsFixture(t)
		f.german(t)
		declare := func(key string, fields ...model.Field) model.Type {
			return model.Type{Key: key, Label: key, Singular: key, Plural: key + "s", Icon: "box", ListColumns: []string{"title"}, Fields: fields}
		}
		budget := model.Text("budget").NotTranslatable().AdminOnly()
		m, err := model.New(declare("post"), declare("talk", budget), declare("event", budget))
		if err != nil {
			t.Fatal(err)
		}
		f.Store = content.NewStore(f.pool, f.notify).WithModel(m)
		return f, &auth.User{ID: f.editor.ID, Role: auth.RoleEditor, Scopes: map[auth.Capability]bool{
			auth.CapEntriesCreate: true, auth.CapEntriesEditAny: true, auth.CapEntriesPublishAny: true}}
	}
	talk := event("deutsch", "de", `{"budget":"secret"}`)
	talk.Type = "talk"
	asEvent := event("deutsch", "de", "")
	t.Run("save", func(t *testing.T) {
		f, writer := setup(t)
		e := f.create(t, talk)
		if _, err := f.Create(t.Context(), withGroup(event("english", "en", ""), e), writer); err != nil {
			t.Fatal(err)
		}
		_, err := f.Save(t.Context(), e.ID, asEvent, writer, content.SaveOptions{Autosave: true})
		wantRefused(t, "new type", err, "type", "entries:read")
		if got := f.save(t, e.ID, asEvent); got.Type != "event" {
			t.Errorf("new type by an editor who may read = %s, want an event", got.Type)
		}
	})
	t.Run("earlier draft", func(t *testing.T) {
		f, writer := setup(t)
		e := f.publish(t, f.create(t, talk))
		draft := f.save(t, e.ID, asEvent)
		if _, err := f.Create(t.Context(), withGroup(event("english", "en", ""), e), writer); err != nil {
			t.Fatal(err)
		}
		_, err := f.PublishDraft(t.Context(), e.ID, draft.Version, writer)
		wantRefused(t, "publish", err, "type", "entries:read")
		_, err = f.PublishDraft(t.Context(), e.ID, draft.Version, f.editor)
		wantRefused(t, "publish by an editor who may read", err, "fields.budget", "follows another one")
		if _, err := f.SetStatusAs(t.Context(), e.ID, "draft", nil, writer); err != nil {
			t.Fatal(err)
		}
		off, err := f.Get(t.Context(), e.ID)
		if err != nil || off.Type != "talk" {
			t.Fatalf("taken off the site as %s, %v, want it to stay a talk", off.Type, err)
		}
		wantFields(t, "fields off the site", off.Fields, `{"budget":"secret"}`)
	})
	// A post becomes an event without a budget while only the draft of the talk
	// is an event, so the writer does not take the type of a live translation.
	t.Run("a draft of the new type", func(t *testing.T) {
		for _, scheduled := range []bool{false, true} {
			t.Run(fmt.Sprintf("scheduled %t", scheduled), func(t *testing.T) {
				f, writer := setup(t)
				post := event("english", "en", "")
				post.Type = "post"
				en := f.create(t, post)
				de := f.publish(t, f.create(t, withGroup(talk, en)))
				f.save(t, de.ID, asEvent)
				if scheduled {
					if _, err := f.ScheduleDraft(t.Context(), de.ID, time.Now().Add(time.Hour), f.editor); err != nil {
						t.Fatal(err)
					}
				}
				if _, err := f.Save(t.Context(), en.ID, event("english", "en", ""), writer, content.SaveOptions{}); err != nil {
					t.Fatal(err)
				}
				draft, err := f.GetForEdit(t.Context(), de.ID)
				if err != nil {
					t.Fatal(err)
				}
				wantFields(t, "draft", draft.Fields, `{"budget":"secret"}`)
				if !scheduled {
					_, err := f.PublishDraft(t.Context(), de.ID, draft.Version, f.editor)
					wantRefused(t, "publish", err, "fields.budget", "follows another one")
					return
				}
				if _, err := f.pool.Exec(t.Context(), `UPDATE entry_drafts SET publish_at = now() - interval '1 minute' WHERE entry_id = $1`, de.ID); err != nil {
					t.Fatal(err)
				}
				if err := f.ApplyDueDraft(t.Context(), de.ID); err != nil {
					t.Fatal(err)
				}
				live, err := f.Get(t.Context(), de.ID)
				if err != nil || live.Type != "talk" {
					t.Fatalf("live entry = %s (%v), want it to stay a talk until its editor decides", live.Type, err)
				}
				wantFields(t, "live fields", live.Fields, `{"budget":"secret"}`)
				if draft, err = f.GetForEdit(t.Context(), de.ID); err != nil || !draft.DraftNeedsReview {
					t.Errorf("the scheduled draft needs review = %t (%v), want its editor asked", draft.DraftNeedsReview, err)
				}
			})
		}
	})
}

// A working draft of a type without the field has no value for it, so changing
// it back to the live type would publish an empty one.
func TestTypeChangeBackDoesNotClearTheLiveAdminOnlyValue(t *testing.T) {
	f := newFieldsFixture(t).hidingModel(t)
	writer := &auth.User{ID: f.editor.ID, Role: auth.RoleEditor, Scopes: map[auth.Capability]bool{auth.CapEntriesEditAny: true, auth.CapEntriesPublishAny: true}}
	in := event("live", "en", `{"tier":"gold"}`)
	e := f.publish(t, f.create(t, in))
	in.Type, in.Fields = "post", nil
	f.save(t, e.ID, in)
	in.Type = "event"
	_, err := f.Save(t.Context(), e.ID, in, writer, content.SaveOptions{})
	wantRefused(t, "change back", err, "type", "entries:read")
	if got := f.save(t, e.ID, in); got.Type != "event" {
		t.Errorf("change back by an editor who may read = %s, want an event", got.Type)
	}
}

// The field was translatable when the source went to the trash, so the
// translation has a link of its own, and the source's target changed type since.
func TestRestoredSourceDoesNotCopyABrokenLink(t *testing.T) {
	f := newFieldsFixture(t)
	f.german(t)
	ada, ben := event("ada", "en", ""), event("ben", "en", "")
	ada.Type, ben.Type = "person", "person"
	old, good := f.create(t, ada), f.create(t, ben)
	f = f.declaring(t, model.Reference("speaker", "person"))
	source := f.create(t, event("english", "en", `{"speaker":"`+old.ID.String()+`"}`))
	german := f.create(t, withGroup(event("deutsch", "de", `{"speaker":"`+good.ID.String()+`"}`), source))
	if _, err := f.SetStatusAs(t.Context(), source.ID, "trash", nil, f.editor); err != nil {
		t.Fatal(err)
	}
	ada.Type = "event"
	f.save(t, old.ID, ada)
	f = f.declaring(t, model.Reference("speaker", "person").NotTranslatable())
	_, err := f.SetStatusAs(t.Context(), source.ID, "draft", nil, f.editor)
	wantRefused(t, "restore", err, "fields.speaker", "must link to an existing person")
	got, err := f.Get(t.Context(), german.ID)
	if err != nil {
		t.Fatal(err)
	}
	wantFields(t, "translation", got.Fields, `{"speaker":"`+good.ID.String()+`"}`)
}

// An author may read entries, but only open their own.
func TestAuthorDoesNotClearATrashedEntryOfAnother(t *testing.T) {
	f := newFieldsFixture(t).declaring(t, model.Text("budget").NotTranslatable().AdminOnly())
	f.german(t)
	author := &auth.User{ID: testdb.User(t, f.pool, "author"), Role: auth.RoleAuthor}
	in := event("english", "en", "")
	in.Type = "person"
	e, err := f.Create(t.Context(), in, author)
	if err != nil {
		t.Fatal(err)
	}
	trashed := f.create(t, withGroup(event("deutsch", "de", `{"budget":"secret"}`), e))
	if _, err := f.SetStatusAs(t.Context(), trashed.ID, "trash", nil, f.editor); err != nil {
		t.Fatal(err)
	}
	in.Type = "event"
	_, err = f.Save(t.Context(), e.ID, in, author, content.SaveOptions{})
	wantRefused(t, "new type by the author", err, "type", "in the trash")
	if got := f.save(t, e.ID, in); got.Type != "event" {
		t.Errorf("new type by an editor = %s, want an event", got.Type)
	}
}

func TestMediaUsageCountsMediaFieldsOnly(t *testing.T) {
	f := newFieldsFixture(t)
	file := f.media(t, "image/png")
	memo, poster := event("memo", "en", `{"memo":"`+file.String()+`"}`), event("poster", "en", `{"poster":"`+file.String()+`"}`)
	used := func() string {
		t.Helper()
		var slugs string
		if err := f.pool.QueryRow(t.Context(), `SELECT coalesce(string_agg(DISTINCT e.slug || CASE WHEN r.in_draft THEN ' draft' ELSE '' END, ', '), '')
			FROM media_references r JOIN entries e ON e.id = r.entry_id WHERE r.media_id = $1 AND r.slot = 'field'`, file).Scan(&slugs); err != nil {
			t.Fatal(err)
		}
		return slugs
	}
	sync := func(f fieldsFixture) {
		t.Helper()
		if err := f.SyncMediaFields(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	before := f.declaring(t, model.Text("memo"))
	sync(before)
	before.publish(t, before.create(t, memo))
	if got := used(); got != "" {
		t.Errorf("uses with the id in a text field = %q, want none", got)
	}

	after := f.declaring(t, model.Text("memo"), model.Media("poster"))
	sync(after)
	after.save(t, after.publish(t, after.create(t, poster)).ID, poster)
	if got, want := used(), "poster, poster draft"; got != want {
		t.Errorf("uses = %q, want %q", got, want)
	}

	renamed := f.declaring(t, model.Text("memo"), model.Media("picture").Was("poster"))
	sync(renamed)
	if got, want := used(), "poster, poster draft"; got != want {
		t.Errorf("uses after the field was renamed = %q, want %q", got, want)
	}
	sync(f.declaring(t, model.Media("memo")))
	if got, want := used(), "memo"; got != want {
		t.Errorf("uses after the media field moved = %q, want %q", got, want)
	}
}

// A save that is still open when the keys change records its uses by the old
// keys, and later starts skip a type whose keys are current.
func TestMediaFieldSyncWaitsForOpenSaves(t *testing.T) {
	f := newFieldsFixture(t)
	file := f.media(t, "image/png")
	if err := f.declaring(t, model.Text("memo")).SyncMediaFields(t.Context()); err != nil {
		t.Fatal(err)
	}
	e := f.create(t, event("poster", "en", `{"venue":"Hall"}`))
	save, err := f.pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = save.Rollback(context.Background()) }()
	if _, err := save.Exec(t.Context(), `UPDATE entries SET fields = fields || jsonb_build_object('poster', $2::text) WHERE id = $1`, e.ID, file.String()); err != nil {
		t.Fatal(err)
	}

	after := f.declaring(t, model.Text("memo"), model.Media("poster"))
	synced := make(chan error, 1)
	go func() { synced <- after.SyncMediaFields(t.Context()) }()
	for deadline, waiting := time.Now().Add(10*time.Second), false; !waiting; time.Sleep(10 * time.Millisecond) {
		if len(synced) > 0 {
			t.Fatalf("sync ended while a save was open (error %v), want it to wait", <-synced)
		}
		if time.Now().After(deadline) {
			t.Fatal("the sync neither ended nor waited for the save")
		}
		if err := f.pool.QueryRow(t.Context(), `SELECT EXISTS (SELECT 1 FROM pg_locks WHERE relation = 'entries'::regclass AND NOT granted
			AND database = (SELECT oid FROM pg_database WHERE datname = current_database()))`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
	}
	if err := save.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := <-synced; err != nil {
		t.Fatal(err)
	}
	var uses int
	if err := f.pool.QueryRow(t.Context(), `SELECT count(*) FROM media_references WHERE media_id = $1 AND entry_id = $2 AND slot = 'field'`, file, e.ID).Scan(&uses); err != nil {
		t.Fatal(err)
	}
	if uses != 1 {
		t.Errorf("uses of the file = %d, want 1", uses)
	}
}

// A publish locks the draft before the entry, and the sync locks the entries
// first.
func TestMediaFieldSyncTriesAgainAfterADeadlock(t *testing.T) {
	f := newFieldsFixture(t)
	if err := f.declaring(t, model.Text("memo")).SyncMediaFields(t.Context()); err != nil {
		t.Fatal(err)
	}
	publish, err := f.pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = publish.Rollback(context.Background()) }()
	if _, err := publish.Exec(t.Context(), `LOCK TABLE entry_drafts IN ROW EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}
	after := f.declaring(t, model.Text("memo"), model.Media("poster"))
	synced := make(chan error, 1)
	go func() { synced <- after.SyncMediaFields(t.Context()) }()
	for deadline, waiting := time.Now().Add(5*time.Second), false; !waiting; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the sync never waited for the drafts")
		}
		if err := f.pool.QueryRow(t.Context(), `SELECT EXISTS (SELECT 1 FROM pg_locks WHERE relation = 'entry_drafts'::regclass AND NOT granted)`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
	}
	// The sync has waited longer, so PostgreSQL ends its transaction.
	if _, err := publish.Exec(t.Context(), `LOCK TABLE entries IN ROW EXCLUSIVE MODE`); err != nil {
		t.Fatalf("publish: %v", err)
	}
	if err := publish.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := <-synced; err != nil {
		t.Fatalf("sync = %v, want it to try again", err)
	}
	var keys []string
	if err := f.pool.QueryRow(t.Context(), `SELECT keys FROM media_field_keys WHERE type = 'event'`).Scan(&keys); err != nil || !slices.Contains(keys, "poster") {
		t.Errorf("media keys = %v, err %v, want poster", keys, err)
	}
}

func TestReferenceToTheSavedEntryUsesItsNewType(t *testing.T) {
	f := newFieldsFixture(t)
	person := content.Input{Type: "person", Slug: "ada", Lang: "en", Title: "Ada"}
	saved := f.create(t, person)
	in := event("ada", "en", `{"venue":"Hall","speakers":["`+saved.ID.String()+`"]}`)
	_, err := f.Save(t.Context(), saved.ID, in, f.editor, content.SaveOptions{})
	wantRefused(t, "a person turned into an event that names itself", err, "fields.speakers", "existing person")
}

// A German entry with no English one is the source of its shared fields, until
// an English one is written.
func pendingSharedEdit(t *testing.T) (f fieldsFixture, german content.Input, draft, english content.Entry) {
	t.Helper()
	f = newFieldsFixture(t)
	f.german(t)
	german = event("quelle", "de", `{"venue":"Halle","starts_on":"2027-01-31"}`)
	live := f.publish(t, f.create(t, german))
	german.Fields = json.RawMessage(`{"starts_on":"2027-02-28"}`)
	draft = f.save(t, live.ID, german)
	in := event("source", "en", `{"venue":"Hall","starts_on":"2027-01-31"}`)
	in.TranslationGroup = &live.TranslationGroup
	return f, german, draft, f.create(t, in)
}

func TestSharedEditSurvivesANewTranslationSource(t *testing.T) {
	const refusal = "now follows another one"
	t.Run("publish", func(t *testing.T) {
		f, _, draft, _ := pendingSharedEdit(t)
		_, err := f.PublishDraft(t.Context(), draft.ID, draft.Version, f.editor)
		wantRefused(t, "publish", err, "fields.starts_on", refusal)
	})
	t.Run("save", func(t *testing.T) {
		f, german, draft, _ := pendingSharedEdit(t)
		german.Fields = nil
		_, err := f.Save(t.Context(), draft.ID, german, f.editor, content.SaveOptions{})
		wantRefused(t, "save", err, "fields.starts_on", refusal)

		german.Fields = json.RawMessage(`{"starts_on":"2027-01-31"}`)
		saved := f.save(t, draft.ID, german)
		if _, err := f.PublishDraft(t.Context(), saved.ID, saved.Version, f.editor); err != nil {
			t.Errorf("publish after giving the change up: %v", err)
		}
	})
	t.Run("the source takes the value", func(t *testing.T) {
		f, _, draft, english := pendingSharedEdit(t)
		f.save(t, english.ID, event("source", "en", `{"starts_on":"2027-02-28"}`))
		got, err := f.GetForEdit(t.Context(), draft.ID)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.PublishDraft(t.Context(), got.ID, got.Version, f.editor); err != nil {
			t.Errorf("publish after the source took the value: %v", err)
		}
	})
	t.Run("another change on the source", func(t *testing.T) {
		f, _, draft, english := pendingSharedEdit(t)
		f.save(t, english.ID, event("source", "en", `{"starts_on":"2027-03-01"}`))
		got, err := f.GetForEdit(t.Context(), draft.ID)
		if err != nil {
			t.Fatal(err)
		}
		wantFields(t, "draft after the source changed", got.Fields, `{"venue":"Halle","starts_on":"2027-02-28","level":"low"}`)
	})
	t.Run("schedule", func(t *testing.T) {
		f := newFieldsFixture(t)
		f.german(t)
		german := event("quelle", "de", `{"venue":"Halle","starts_on":"2027-01-31"}`)
		live := f.publish(t, f.create(t, german))
		german.Fields = json.RawMessage(`{"starts_on":"2027-02-28"}`)
		f.save(t, live.ID, german)
		if _, err := f.ScheduleDraft(t.Context(), live.ID, time.Now().Add(time.Hour), f.editor); err != nil {
			t.Fatal(err)
		}
		in := event("source", "en", `{"venue":"Hall","starts_on":"2027-01-31"}`)
		in.TranslationGroup = &live.TranslationGroup
		f.create(t, in)
		if _, err := f.pool.Exec(t.Context(), `UPDATE entry_drafts SET publish_at = now() - interval '1 minute' WHERE entry_id = $1`, live.ID); err != nil {
			t.Fatal(err)
		}
		if err := f.ApplyDueDraft(t.Context(), live.ID); err != nil {
			t.Fatal(err)
		}
		got, err := f.GetForEdit(t.Context(), live.ID)
		if err != nil {
			t.Fatal(err)
		}
		if !got.HasDraft || !strings.Contains(got.DraftNeedsReviewReason, refusal) {
			t.Errorf("draft kept = %t, reason %q, want it kept for review", got.HasDraft, got.DraftNeedsReviewReason)
		}
		wantFields(t, "scheduled draft", got.Fields, `{"venue":"Halle","starts_on":"2027-02-28","level":"low"}`)
	})
}

// A published post becomes an event in its working draft and gets the shared
// value of the English event. Nobody chose it in the draft, so it follows the
// event, while one the draft had before there was an event stays.
func TestSharedFieldsFollowIntoADraftOfTheirType(t *testing.T) {
	setup := func(t *testing.T) (f fieldsFixture, german content.Entry, turn func(fields string)) {
		t.Helper()
		f = newFieldsFixture(t)
		f.german(t)
		german = f.publish(t, f.create(t, validInput("quelle", "de")))
		return f, german, func(fields string) { f.save(t, german.ID, event("quelle", "de", fields)) }
	}
	english := func(startsOn string) content.Input {
		return event("source", "en", `{"venue":"Hall","starts_on":"`+startsOn+`"}`)
	}
	wantDraft := func(t *testing.T, f fieldsFixture, id uuid.UUID, startsOn string) content.Entry {
		t.Helper()
		e, err := f.GetForEdit(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		wantFields(t, "working draft", e.Fields, `{"venue":"Halle","starts_on":"`+startsOn+`","level":"low"}`)
		return e
	}
	t.Run("the source's value", func(t *testing.T) {
		f, german, turn := setup(t)
		source := f.publish(t, f.create(t, withGroup(english("2027-01-31"), german)))
		turn(`{"venue":"Halle"}`)
		if _, err := f.ScheduleDraft(t.Context(), german.ID, time.Now().Add(time.Hour), f.editor); err != nil {
			t.Fatal(err)
		}
		draft := f.save(t, source.ID, english("2027-02-28"))
		f.notify.Reset()
		if _, err := f.PublishDraft(t.Context(), draft.ID, draft.Version, f.editor); err != nil {
			t.Fatal(err)
		}
		if calls := f.notify.Calls(); len(calls) != 1 || slices.Contains(calls[0], "entry:"+german.ID.String()) {
			t.Errorf("deploy calls = %+v, want one without the post, which looks the same", calls)
		}
		if live, err := f.Get(t.Context(), german.ID); err != nil || live.Type != "post" || string(live.Fields) != "{}" {
			t.Errorf("live entry = %s %s (%v), want the post as it was", live.Type, live.Fields, err)
		}
		if got := wantDraft(t, f, german.ID, "2027-02-28"); got.DraftNeedsReview {
			t.Errorf("the scheduled draft needs review (%s), want its schedule kept", got.DraftNeedsReviewReason)
		}
		if _, err := f.pool.Exec(t.Context(), `UPDATE entry_drafts SET publish_at = now() - interval '1 minute' WHERE entry_id = $1`, german.ID); err != nil {
			t.Fatal(err)
		}
		if err := f.ApplyDueDraft(t.Context(), german.ID); err != nil {
			t.Fatal(err)
		}
		live, err := f.Get(t.Context(), german.ID)
		if err != nil || live.Type != "event" {
			t.Fatalf("live entry = %s (%v), want the event", live.Type, err)
		}
		wantFields(t, "live event", live.Fields, `{"venue":"Halle","starts_on":"2027-02-28","level":"low"}`)
	})
	t.Run("a source that is not live", func(t *testing.T) {
		f, german, turn := setup(t)
		source := f.create(t, withGroup(english("2027-01-31"), german))
		turn(`{"venue":"Halle"}`)
		contributor := &auth.User{ID: testdb.User(t, f.pool, "contributor"), Role: auth.RoleContributor}
		if _, err := f.pool.Exec(t.Context(), `UPDATE entries SET author_id = $2 WHERE id = $1`, source.ID, contributor.ID); err != nil {
			t.Fatal(err)
		}
		// Nothing of the live post changes, so this needs no right to publish it.
		if _, err := f.Save(t.Context(), source.ID, english("2027-02-28"), contributor, content.SaveOptions{}); err != nil {
			t.Fatal(err)
		}
		wantDraft(t, f, german.ID, "2027-02-28")
		if _, err := f.ScheduleDraft(t.Context(), german.ID, time.Now().Add(time.Hour), f.editor); err != nil {
			t.Fatal(err)
		}
		_, err := f.Save(t.Context(), source.ID, english("2027-03-31"), contributor, content.SaveOptions{})
		wantRefused(t, "contributor's change to a scheduled draft", err, "fields.starts_on", "may publish that translation")
	})
	t.Run("a value of the draft's own", func(t *testing.T) {
		f, german, turn := setup(t)
		turn(`{"venue":"Halle","starts_on":"2027-02-28"}`)
		source := f.create(t, withGroup(english("2027-01-31"), german))
		f.save(t, source.ID, english("2027-03-31"))
		wantDraft(t, f, german.ID, "2027-02-28")
	})
}

// An entry has to be able to leave the public site whatever its draft holds.
// The other languages keep the shared value, so the entry does too, and the
// draft's stays in a revision.
func TestUnpublishKeepsSharedFieldsEqual(t *testing.T) {
	wantKept := func(t *testing.T, f fieldsFixture, id uuid.UUID, fields, inRevision string) {
		t.Helper()
		got, err := f.SetStatusAs(t.Context(), id, "draft", nil, f.editor)
		if err != nil {
			t.Fatalf("unpublish: %v", err)
		}
		wantFields(t, "unpublished entry", got.Fields, fields)
		revisions, err := f.ListRevisions(t.Context(), id)
		if err != nil || len(revisions) == 0 {
			t.Fatalf("revisions = %v, %v", revisions, err)
		}
		draft, err := f.GetRevision(t.Context(), id, revisions[0].ID)
		if err != nil {
			t.Fatal(err)
		}
		wantFields(t, "newest revision", draft.Fields, inRevision)
		if !strings.Contains(draft.Note, "shared fields") {
			t.Errorf("revision note = %q, want it to say why the shared value was not kept", draft.Note)
		}
	}
	t.Run("another entry became the source", func(t *testing.T) {
		f, _, draft, _ := pendingSharedEdit(t)
		wantKept(t, f, draft.ID, `{"venue":"Halle","starts_on":"2027-01-31","level":"low"}`,
			`{"venue":"Halle","starts_on":"2027-02-28","level":"low"}`)
	})
	t.Run("a live translation may not change", func(t *testing.T) {
		f := newFieldsFixture(t)
		f.german(t)
		if _, err := f.pool.Exec(t.Context(), `INSERT INTO languages (code, url_prefix) VALUES ('fr', 'fr') ON CONFLICT (code) DO NOTHING`); err != nil {
			t.Fatal(err)
		}
		source := f.publish(t, f.create(t, event("source", "en", `{"venue":"Hall","starts_on":"2027-01-31"}`)))
		translation := func(slug, lang string) content.Entry {
			in := event(slug, lang, `{"venue":"Halle"}`)
			in.TranslationGroup = &source.TranslationGroup
			return f.create(t, in)
		}
		// The first translation may take the new value and the live one may not.
		quelle := translation("quelle", "de")
		live := f.publish(t, translation("origine", "fr"))
		f.save(t, source.ID, event("source", "en", `{"venue":"Barn","starts_on":"2027-02-28"}`))
		f.requireApproval(t, true)
		wantKept(t, f, source.ID, `{"venue":"Barn","starts_on":"2027-01-31","level":"low"}`,
			`{"venue":"Barn","starts_on":"2027-02-28","level":"low"}`)
		for _, id := range []uuid.UUID{quelle.ID, live.ID} {
			got, err := f.Get(t.Context(), id)
			if err != nil {
				t.Fatal(err)
			}
			wantFields(t, got.Lang+" translation", got.Fields, `{"venue":"Halle","starts_on":"2027-01-31","level":"low"}`)
		}
	})
}

func TestUnpublishKeepsFieldsUnderTheLimit(t *testing.T) {
	f := newFieldsFixture(t).declaring(t, model.Textarea("notes"), model.Textarea("terms").NotTranslatable())
	f.german(t)
	long := strings.Repeat("a", 150<<10)
	onSite, draft := `{"notes":"short","terms":"`+long+`"}`, `{"notes":"`+long+`","terms":"short"}`
	source := f.publish(t, f.create(t, event("big", "en", onSite)))
	in := event("gross", "de", `{"notes":"kurz"}`)
	in.TranslationGroup = &source.TranslationGroup
	f.publish(t, f.create(t, in))
	f.save(t, source.ID, event("big", "en", draft))
	f.requireApproval(t, true)

	got, err := f.SetStatusAs(t.Context(), source.ID, "draft", nil, f.editor)
	if err != nil {
		t.Fatal(err)
	}
	if size := content.StoredSize(got.Fields); size > content.MaxFieldsBytes {
		t.Errorf("fields take %d KiB, more than the limit", size>>10)
	}
	wantFields(t, "unpublished entry", got.Fields, onSite)
	revisions, err := f.ListRevisions(t.Context(), source.ID)
	if err != nil || len(revisions) == 0 {
		t.Fatalf("revisions = %v, %v", revisions, err)
	}
	kept, err := f.GetRevision(t.Context(), source.ID, revisions[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	wantFields(t, "newest revision", kept.Fields, draft)
}

// One save can change an entry's language and a shared value, and the new
// language decides whether the entry is the source.
func TestSharedSourceFollowsTheSavedLanguage(t *testing.T) {
	setup := func(t *testing.T) (fieldsFixture, content.Entry) {
		t.Helper()
		f := newFieldsFixture(t)
		f.german(t)
		if _, err := f.pool.Exec(t.Context(), `INSERT INTO languages (code, url_prefix) VALUES ('fr', 'fr') ON CONFLICT (code) DO NOTHING`); err != nil {
			t.Fatal(err)
		}
		return f, f.create(t, event("quelle", "de", `{"venue":"Halle","starts_on":"2027-01-31"}`))
	}
	join := func(t *testing.T, f fieldsFixture, slug, lang string, group uuid.UUID) content.Entry {
		t.Helper()
		in := event(slug, lang, `{"venue":"Hall"}`)
		in.TranslationGroup = &group
		return f.create(t, in)
	}
	t.Run("the source leaves the default language", func(t *testing.T) {
		f, german := setup(t)
		english := join(t, f, "source", "en", german.TranslationGroup)
		_, err := f.Save(t.Context(), english.ID, event("source", "fr", `{"starts_on":"2027-02-28"}`), f.editor, content.SaveOptions{})
		wantRefused(t, "shared change with a move to French", err, "fields.starts_on", "same in every language")
	})
	t.Run("a translation takes the default language", func(t *testing.T) {
		f, german := setup(t)
		french := join(t, f, "source", "fr", german.TranslationGroup)
		f.save(t, french.ID, event("source", "en", `{"starts_on":"2027-02-28"}`))
		got, err := f.Get(t.Context(), german.ID)
		if err != nil {
			t.Fatal(err)
		}
		wantFields(t, "German entry", got.Fields, `{"venue":"Halle","starts_on":"2027-02-28","level":"low"}`)
	})
}

func (f fieldsFixture) wantTakenOff(t *testing.T, id uuid.UUID, status, lang, title, fields, inRevision string) {
	t.Helper()
	got, err := f.SetStatusAs(t.Context(), id, status, nil, f.editor)
	if err != nil {
		t.Fatalf("status %s: %v", status, err)
	}
	if got.Status != status || got.Lang != lang || got.Title != title {
		t.Errorf("entry = %s %s %q, want %s %s %q", got.Status, got.Lang, got.Title, status, lang, title)
	}
	wantFields(t, "fields off the site", got.Fields, fields)
	revisions, err := f.ListRevisions(t.Context(), id)
	if err != nil || len(revisions) == 0 {
		t.Fatalf("revisions = %v, %v", revisions, err)
	}
	draft, err := f.GetRevision(t.Context(), id, revisions[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	wantFields(t, "newest revision", draft.Fields, inRevision)
	if draft.Note == "" {
		t.Error("the newest revision has no note, want it to say what the entry kept")
	}
}

// A draft can move to a language where neither its own unique value nor the one
// the other languages share is free.
func TestUnpublishKeepsUniqueFieldsUniqueInTheDraftsLanguage(t *testing.T) {
	for _, status := range []string{"draft", "private", "trash"} {
		t.Run(status, func(t *testing.T) {
			f := newFieldsFixture(t).declaring(t, model.Text("code").Unique().NotTranslatable())
			f.german(t)
			if _, err := f.pool.Exec(t.Context(), `INSERT INTO languages (code, url_prefix) VALUES ('fr', 'fr') ON CONFLICT (code) DO NOTHING`); err != nil {
				t.Fatal(err)
			}
			german := f.publish(t, f.create(t, event("quelle", "de", `{"code":"A"}`)))
			tags := terms.NewStore(f.pool, f.notify)
			tag, err := tags.Create(t.Context(), terms.Input{Taxonomy: "tag", Slug: "neu", Lang: "de", Name: "Neu"})
			if err != nil {
				t.Fatal(err)
			}
			if err := tags.SetEntryTermsBy(t.Context(), german.ID, []uuid.UUID{tag.ID}, "", f.editor); err != nil {
				t.Fatal(err)
			}
			in := event("origine", "fr", `{"code":"B"}`)
			in.Title = "Origine"
			f.save(t, german.ID, in)
			english := event("source", "en", "")
			english.TranslationGroup = &german.TranslationGroup
			f.create(t, english)
			f.create(t, event("autre", "fr", `{"code":"A"}`))

			f.wantTakenOff(t, german.ID, status, "de", "Origine", `{"code":"A"}`, `{"code":"B"}`)
			var french int
			if err := f.pool.QueryRow(t.Context(), `SELECT count(*) FROM entries WHERE lang = 'fr' AND fields ->> 'code' = 'A'`).Scan(&french); err != nil {
				t.Fatal(err)
			}
			if french != 1 {
				t.Errorf("%d French entries have code A, want 1", french)
			}
			var tagged bool
			if err := f.pool.QueryRow(t.Context(), `SELECT EXISTS (SELECT 1 FROM entry_terms WHERE entry_id = $1 AND term_id = $2)`, german.ID, tag.ID).Scan(&tagged); err != nil {
				t.Fatal(err)
			}
			if !tagged {
				t.Error("the entry stayed German and lost its German tag")
			}
		})
	}
}

// A linked entry can change type after the working draft was saved. Scheduling
// the entry then refuses the draft as publishing it does, and taking the entry
// off the site works without the draft's fields.
func TestFoldedDraftIsCheckedLikeAPublishedOne(t *testing.T) {
	setup := func(t *testing.T) (fieldsFixture, content.Entry, string) {
		t.Helper()
		f := newFieldsFixture(t)
		person := content.Input{Type: "person", Slug: "ada", Lang: "en", Title: "Ada"}
		ada := f.create(t, person)
		live := f.publish(t, f.create(t, event("meetup", "en", `{"venue":"Hall"}`)))
		fields := `{"venue":"Barn","level":"low","speakers":["` + ada.ID.String() + `"]}`
		in := event("meetup", "en", fields)
		in.Title = "Retitled"
		draft := f.save(t, live.ID, in)
		person.Type = "post"
		f.save(t, ada.ID, person)
		return f, draft, fields
	}
	at := time.Now().Add(time.Hour)
	t.Run("scheduled", func(t *testing.T) {
		f, draft, _ := setup(t)
		_, err := f.PublishDraft(t.Context(), draft.ID, draft.Version, f.editor)
		wantRefused(t, "publish the draft", err, "fields.speakers", "existing person")
		_, err = f.SetStatusAs(t.Context(), draft.ID, "scheduled", &at, f.editor)
		wantRefused(t, "schedule the entry", err, "fields.speakers", "existing person")
		got, err := f.GetForEdit(t.Context(), draft.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.Status != "published" || !got.HasDraft {
			t.Errorf("entry after the refusal = %s, draft %t, want it published with its draft", got.Status, got.HasDraft)
		}
	})
	t.Run("scheduled with a shared value of its own", func(t *testing.T) {
		f, _, draft, _ := pendingSharedEdit(t)
		_, err := f.SetStatusAs(t.Context(), draft.ID, "scheduled", &at, f.editor)
		wantRefused(t, "schedule the entry", err, "fields.starts_on", "now follows another one")
	})
	for _, status := range []string{"draft", "private", "trash"} {
		t.Run(status, func(t *testing.T) {
			f, draft, fields := setup(t)
			f.wantTakenOff(t, draft.ID, status, "en", "Retitled", `{"venue":"Hall","level":"low"}`, fields)
		})
	}
}

// The fields the entry had on the site go with its draft into another language
// or type only when they are allowed there.
func TestUnpublishTakesTheSitesFieldsIntoTheDraftsLanguageAndType(t *testing.T) {
	setup := func(t *testing.T, live content.Input) (fieldsFixture, content.Entry, string) {
		t.Helper()
		f := newFieldsFixture(t)
		f.german(t)
		person := content.Input{Type: "person", Slug: "ada", Lang: "en", Title: "Ada"}
		ada := f.create(t, person)
		entry := f.publish(t, f.create(t, live))
		fields := `{"venue":"Barn","level":"low","speakers":["` + ada.ID.String() + `"]}`
		in := event("treffen", "de", fields)
		in.Title = "Treffen"
		f.save(t, entry.ID, in)
		person.Type = "post"
		f.save(t, ada.ID, person)
		return f, entry, fields
	}
	t.Run("allowed", func(t *testing.T) {
		f, entry, fields := setup(t, event("meetup", "en", `{"venue":"Hall"}`))
		f.wantTakenOff(t, entry.ID, "draft", "de", "Treffen", `{"venue":"Hall","level":"low"}`, fields)
	})
	t.Run("without a required field", func(t *testing.T) {
		f, entry, _ := setup(t, validInput("meetup", "en"))
		f.wantTakenOff(t, entry.ID, "draft", "en", "Treffen", `{}`, `{}`)
		got, err := f.Get(t.Context(), entry.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.Type != "post" || got.Slug != "meetup" {
			t.Errorf("entry = %s at %q, want the post at its own address", got.Type, got.Slug)
		}
	})
}

func TestTranslationAlignmentReadsFieldsAsTheSourcesType(t *testing.T) {
	f := newFieldsFixture(t)
	f.german(t)
	in := validInput("source", "en")
	source := f.publish(t, f.create(t, in))
	german := validInput("quelle", "de")
	german.TranslationGroup = &source.TranslationGroup
	translation := f.create(t, german)
	in.Type, in.Fields = "event", json.RawMessage(`{"venue":"Hall"}`)
	f.save(t, source.ID, in)
	a, err := f.TranslationAlignment(t.Context(), translation.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !a.FieldsChanged {
		t.Error("fields_changed = false after the source's draft became an event with a venue, want true")
	}
}

// The recorded source and the one of today are each read as the type they had.
func TestTranslationAlignmentReadsTheRecordedFieldsAsTheirOwnType(t *testing.T) {
	f := newFieldsFixture(t)
	f.german(t)
	source := f.publish(t, f.create(t, event("source", "en", `{"venue":"Hall"}`)))
	german := event("quelle", "de", `{"venue":"Halle"}`)
	german.TranslationGroup = &source.TranslationGroup
	translation := f.create(t, german)
	f.save(t, source.ID, validInput("source", "en"))
	a, err := f.TranslationAlignment(t.Context(), translation.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !a.FieldsChanged {
		t.Error("fields_changed = false after the source's draft lost its venue with its type, want true")
	}
}

func withGroup(in content.Input, of content.Entry) content.Input {
	in.TranslationGroup = &of.TranslationGroup
	return in
}

// Every way an entry becomes the source of its group leaves the whole group
// with one shared value, entries in the trash included.
func TestNewSourceHasTheSharedFieldsOfItsGroup(t *testing.T) {
	setup := func(t *testing.T) fieldsFixture {
		t.Helper()
		f := newFieldsFixture(t)
		f.german(t)
		if _, err := f.pool.Exec(t.Context(), `INSERT INTO languages (code, url_prefix) VALUES ('fr', 'fr') ON CONFLICT (code) DO NOTHING`); err != nil {
			t.Fatal(err)
		}
		return f
	}
	join := func(t *testing.T, f fieldsFixture, to content.Entry, slug, lang, startsOn string) content.Entry {
		t.Helper()
		return f.create(t, withGroup(event(slug, lang, `{"venue":"Halle","starts_on":"`+startsOn+`"}`), to))
	}
	status := func(t *testing.T, f fieldsFixture, e content.Entry, status string) content.Entry {
		t.Helper()
		e, err := f.SetStatusAs(t.Context(), e.ID, status, nil, f.editor)
		if err != nil {
			t.Fatalf("status %s: %v", status, err)
		}
		return e
	}
	wantShared := func(t *testing.T, f fieldsFixture, group uuid.UUID, want string) {
		t.Helper()
		rows, err := f.pool.Query(t.Context(), `SELECT lang, coalesce(fields ->> 'starts_on', '') FROM entries WHERE translation_group = $1 AND type = 'event'`, group)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		for rows.Next() {
			var lang, got string
			if err := rows.Scan(&lang, &got); err != nil {
				t.Fatal(err)
			}
			if got != want {
				t.Errorf("%s starts_on = %q, want %q", lang, got, want)
			}
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
	}
	const first, second, third = "2027-01-31", "2027-02-28", "2027-03-31"
	source := func(t *testing.T, f fieldsFixture) content.Entry {
		t.Helper()
		return f.create(t, event("source", "en", `{"venue":"Hall","starts_on":"`+first+`"}`))
	}

	t.Run("restored from the trash", func(t *testing.T) {
		f := setup(t)
		english := status(t, f, source(t, f), "trash")
		german := f.publish(t, join(t, f, english, "quelle", "de", second))
		status(t, f, english, "draft")
		wantShared(t, f, english.TranslationGroup, second)
		f.publish(t, english)
		wantShared(t, f, german.TranslationGroup, second)
		f.save(t, english.ID, event("source", "en", `{"starts_on":"`+third+`"}`))
		draft, err := f.GetForEdit(t.Context(), english.ID)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.PublishDraft(t.Context(), draft.ID, draft.Version, f.editor); err != nil {
			t.Fatal(err)
		}
		wantShared(t, f, german.TranslationGroup, third)
	})
	// The values can differ when the field was translatable before.
	t.Run("restored with a value of its own", func(t *testing.T) {
		f := setup(t)
		english := source(t, f)
		german := join(t, f, english, "quelle", "de", first)
		status(t, f, english, "trash")
		if _, err := f.pool.Exec(t.Context(), `UPDATE entries SET fields = fields || '{"starts_on":"2027-02-28"}', status = 'published' WHERE id = $1`, german.ID); err != nil {
			t.Fatal(err)
		}
		f.requireApproval(t, true)
		_, err := f.SetStatusAs(t.Context(), english.ID, "draft", nil, f.editor)
		wantRefused(t, "restore over a live translation", err, "fields.starts_on", "the site requires approval")
		f.requireApproval(t, false)
		status(t, f, english, "draft")
		wantShared(t, f, english.TranslationGroup, first)
	})
	for name, leave := range map[string]func(t *testing.T, f fieldsFixture, e content.Entry){
		"the source is trashed": func(t *testing.T, f fieldsFixture, e content.Entry) { status(t, f, e, "trash") },
		"the source is deleted": func(t *testing.T, f fieldsFixture, e content.Entry) {
			if err := f.Delete(t.Context(), e.ID, f.editor); err != nil {
				t.Fatal(err)
			}
		},
		"the source changes language": func(t *testing.T, f fieldsFixture, e content.Entry) { f.save(t, e.ID, event("source", "fr", "")) },
		"the source changes type":     func(t *testing.T, f fieldsFixture, e content.Entry) { f.save(t, e.ID, validInput("source", "en")) },
		"the default language changes": func(t *testing.T, f fieldsFixture, _ content.Entry) {
			makeDefault := func(ctx context.Context, code string) {
				if _, err := f.pool.Exec(ctx, `UPDATE languages SET is_default = false, url_prefix = code WHERE is_default`); err != nil {
					t.Error(err)
				}
				if _, err := f.pool.Exec(ctx, `UPDATE languages SET is_default = true, url_prefix = '' WHERE code = $1`, code); err != nil {
					t.Error(err)
				}
			}
			t.Cleanup(func() { makeDefault(context.Background(), "en") })
			makeDefault(t.Context(), "de")
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := setup(t)
			// The German entry is older, so it is next in line in any language.
			german := f.create(t, event("quelle", "de", `{"venue":"Halle","starts_on":"`+first+`"}`))
			english := join(t, f, german, "source", "en", first)
			f.save(t, english.ID, event("source", "en", `{"starts_on":"`+second+`"}`))
			leave(t, f, english)
			wantShared(t, f, german.TranslationGroup, second)
			f.save(t, german.ID, event("quelle", "de", `{"starts_on":"`+third+`"}`))
			wantShared(t, f, german.TranslationGroup, third)
		})
	}
	// The person has no fields before or after, so its stored values do not change.
	for _, tc := range []struct{ german, want string }{{"draft", first}, {"trash", ""}} {
		t.Run("an entry changes to the type of one in "+tc.german, func(t *testing.T) {
			f := newFieldsFixture(t).declaring(t, model.Date("starts_on").NotTranslatable())
			f.german(t)
			english := f.create(t, content.Input{Type: "person", Slug: "source", Lang: "en", Title: "Ada"})
			german := f.create(t, withGroup(event("quelle", "de", `{"starts_on":"`+first+`"}`), english))
			status(t, f, german, tc.german)
			f.save(t, english.ID, event("source", "en", ""))
			wantShared(t, f, german.TranslationGroup, tc.want)
		})
	}
	// Trashing the source must not put the value only its draft has on the site.
	t.Run("the source is trashed with a draft", func(t *testing.T) {
		f := setup(t)
		english := f.publish(t, source(t, f))
		german := f.publish(t, join(t, f, english, "quelle", "de", first))
		f.save(t, english.ID, event("source", "en", `{"starts_on":"`+second+`"}`))
		status(t, f, english, "trash")
		wantShared(t, f, german.TranslationGroup, first)
	})
}
