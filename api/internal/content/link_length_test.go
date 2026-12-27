package content_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/model"
	"gocms/api/internal/testdb"
)

const linkLengthProblem = "link href must be at most 2048 characters"

func hrefOfLength(length int) string {
	prefix := "https://example.com/"
	return prefix + strings.Repeat("a", length-len(prefix))
}

func linkedTextBody(href string) json.RawMessage {
	return json.RawMessage(`[{"_type":"block","markDefs":[{"_key":"l1","_type":"link","href":"` + href + `"}],"children":[{"_type":"span","text":"Hello","marks":["l1"]}]}]`)
}

func buttonBlock(href string) string {
	return `{"_type":"button","text":"Go","href":"` + href + `"}`
}

func longLinkBody(kind, href string) json.RawMessage {
	switch kind {
	case "text mark":
		return linkedTextBody(href)
	case "button":
		return json.RawMessage(`[` + buttonBlock(href) + `]`)
	case "column button":
		return json.RawMessage(`[{"_type":"sectionColumns","columns":[{"blocks":[` + buttonBlock(href) + `]},{"blocks":[]}]}]`)
	case "card":
		return json.RawMessage(`[{"_type":"sectionCards","cards":[{"title":"One","href":"` + href + `"},{"title":"Two"}]}]`)
	case "section button":
		return json.RawMessage(`[{"_type":"sectionHero","heading":"Welcome","buttons":[{"text":"Go","href":"` + href + `"}]}]`)
	case "card with block type":
		return json.RawMessage(`[{"_type":"sectionCards","cards":[{"_type":"block","title":"One","href":"` + href + `"},{"title":"Two"}]}]`)
	case "section button with block type":
		return json.RawMessage(`[{"_type":"sectionHero","heading":"Welcome","buttons":[{"_type":"block","text":"Go","href":"` + href + `"}]}]`)
	case "cta button with block type":
		return json.RawMessage(`[{"_type":"sectionCta","heading":"Welcome","button":{"_type":"block","text":"Go","href":"` + href + `"}}]`)
	case "logo with block type":
		return json.RawMessage(`[{"_type":"sectionLogos","logos":[{"_type":"block","src":"/media/l.png","alt":"One","width":10,"height":10,"href":"` + href + `"}]}]`)
	case "answer mark":
		return json.RawMessage(`[{"_type":"sectionFaq","items":[{"question":"Why?","answer":` + string(linkedTextBody(href)) + `}]}]`)
	}
	panic(kind)
}

func TestSaveRefusesLinksOver2048Characters(t *testing.T) {
	pool := testdb.Open(t)
	store := content.NewStore(pool, &testdb.Notifier{})
	editor := &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor}
	over := hrefOfLength(2049)
	for _, kind := range []string{"text mark", "button", "column button", "card", "section button", "answer mark", "card with block type", "section button with block type", "cta button with block type", "logo with block type"} {
		t.Run(kind, func(t *testing.T) {
			in := validInput("long-link-"+strings.ReplaceAll(kind, " ", "-"), "en")
			in.Body = longLinkBody(kind, over)
			_, err := store.Create(t.Context(), in, editor)
			var ve content.ValidationError
			if !errors.As(err, &ve) || ve.Field != "body" || !strings.Contains(ve.Msg, linkLengthProblem) {
				t.Fatalf("create error = %#v, want a body refusal saying %q", err, linkLengthProblem)
			}
		})
	}

	in := validInput("long-link-at-the-limit", "en")
	in.Body = linkedTextBody(hrefOfLength(2048))
	if _, err := store.Create(t.Context(), in, editor); err != nil {
		t.Fatalf("create with a 2,048-character link: %v", err)
	}
}

func TestSaveKeepsAnUnchangedLongLink(t *testing.T) {
	pool := testdb.Open(t)
	store := content.NewStore(pool, &testdb.Notifier{})
	editor := &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor}
	long := hrefOfLength(2049)
	entry, err := store.Create(t.Context(), validInput("legacy-long-link", "en"), editor)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	body := linkedTextBody(long)
	if _, err := pool.Exec(t.Context(), `UPDATE entries SET body = $2::jsonb WHERE id = $1`, entry.ID, body); err != nil {
		t.Fatalf("store the legacy link: %v", err)
	}

	in := validInput("legacy-long-link", "en")
	in.Title = "Edited beside the legacy link"
	in.Body = body
	if _, err := store.Update(t.Context(), entry.ID, in, nil); err != nil {
		t.Fatalf("save with the long link unchanged: %v", err)
	}

	in.Body = linkedTextBody(long + "b")
	_, err = store.Update(t.Context(), entry.ID, in, nil)
	var ve content.ValidationError
	if !errors.As(err, &ve) || ve.Field != "body" || !strings.Contains(ve.Msg, linkLengthProblem) {
		t.Fatalf("save with a changed long link error = %#v, want a body refusal saying %q", err, linkLengthProblem)
	}
}

func urlFieldStore(t *testing.T) (*content.Store, *auth.User, *pgxpool.Pool) {
	t.Helper()
	return urlFieldsStore(t, model.URL("website"))
}

func urlFieldsStore(t *testing.T, fields ...model.Field) (*content.Store, *auth.User, *pgxpool.Pool) {
	t.Helper()
	post := model.Type{Key: "post", Label: "post", Singular: "post", Plural: "posts", Icon: "box", URLPattern: "/posts/{slug}", ListColumns: []string{"title"}, Fields: fields}
	m, err := model.New(post)
	if err != nil {
		t.Fatal(err)
	}
	pool := testdb.Open(t)
	return content.NewStore(pool, &testdb.Notifier{}).WithModel(m), &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor}, pool
}

func storedFields(t *testing.T, pool *pgxpool.Pool, id string) json.RawMessage {
	t.Helper()
	var fields json.RawMessage
	if err := pool.QueryRow(t.Context(), `SELECT fields FROM entries WHERE id = $1`, id).Scan(&fields); err != nil {
		t.Fatalf("read the stored fields: %v", err)
	}
	return fields
}

func TestSaveRefusesAURLFieldOver2048Characters(t *testing.T) {
	store, editor, _ := urlFieldStore(t)
	in := validInput("long-url-field", "en")
	in.Fields = json.RawMessage(`{"website":"` + hrefOfLength(2049) + `"}`)
	_, err := store.Create(t.Context(), in, editor)
	var ve content.ValidationError
	if !errors.As(err, &ve) || ve.Field != "fields.website" || !strings.Contains(ve.Msg, linkLengthProblem) {
		t.Fatalf("create error = %#v, want a fields.website refusal saying %q", err, linkLengthProblem)
	}

	in.Slug = "url-field-at-the-limit"
	in.Fields = json.RawMessage(`{"website":"` + hrefOfLength(2048) + `"}`)
	if _, err := store.Create(t.Context(), in, editor); err != nil {
		t.Fatalf("create with a 2,048-character URL field: %v", err)
	}
}

func TestSaveKeepsAnUnchangedLongURLField(t *testing.T) {
	store, editor, pool := urlFieldStore(t)
	entry, err := store.Create(t.Context(), validInput("legacy-url-field", "en"), editor)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	long := hrefOfLength(2049)
	if _, err := pool.Exec(t.Context(), `UPDATE entries SET fields = $2::jsonb WHERE id = $1`, entry.ID, `{"website":"`+long+`"}`); err != nil {
		t.Fatalf("store the legacy field: %v", err)
	}

	in := validInput("legacy-url-field", "en")
	in.Title = "Edited beside the legacy field"
	if _, err := store.Update(t.Context(), entry.ID, in, nil); err != nil {
		t.Fatalf("save with the long URL field unchanged: %v", err)
	}
	if got, want := storedFields(t, pool, entry.ID.String()), json.RawMessage(`{"website":"`+long+`"}`); !sameJSONValue(t, got, want) {
		t.Fatalf("stored fields after the title edit = %s, want the legacy address kept as %s", got, want)
	}

	in.Fields = json.RawMessage(`{"website":"` + long + `b"}`)
	_, err = store.Update(t.Context(), entry.ID, in, nil)
	var ve content.ValidationError
	if !errors.As(err, &ve) || ve.Field != "fields.website" || !strings.Contains(ve.Msg, linkLengthProblem) {
		t.Fatalf("save with a changed long URL field error = %#v, want a fields.website refusal saying %q", err, linkLengthProblem)
	}
}

func TestSaveRefusesATranslationsLongURLInATranslatableField(t *testing.T) {
	store, editor, pool := urlFieldsStore(t, model.URL("website"), model.URL("shared_site").NotTranslatable())
	if _, err := pool.Exec(t.Context(), `INSERT INTO languages (code, url_prefix) VALUES ('de', 'de') ON CONFLICT (code) DO NOTHING`); err != nil {
		t.Fatal(err)
	}
	english, err := store.Create(t.Context(), validInput("legacy-url-source", "en"), editor)
	if err != nil {
		t.Fatalf("create source: %v", err)
	}
	in := validInput("legacy-url-translation", "de")
	in.TranslationGroup = &english.TranslationGroup
	in.Fields = json.RawMessage(`{"website":"https://short.example/"}`)
	translation, err := store.Create(t.Context(), in, editor)
	if err != nil {
		t.Fatalf("create translation: %v", err)
	}
	long := hrefOfLength(2049)
	sharedLong := long + "s"
	if _, err := pool.Exec(t.Context(), `UPDATE entries SET fields = $2::jsonb WHERE id = $1`, english.ID, `{"website":"`+long+`","shared_site":"`+sharedLong+`"}`); err != nil {
		t.Fatalf("store the source's legacy fields: %v", err)
	}

	in.Fields = json.RawMessage(`{"website":"` + long + `"}`)
	_, err = store.Update(t.Context(), translation.ID, in, nil)
	var ve content.ValidationError
	if !errors.As(err, &ve) || ve.Field != "fields.website" || !strings.Contains(ve.Msg, linkLengthProblem) {
		t.Fatalf("copying another translation's long translatable address error = %#v, want a fields.website refusal saying %q", err, linkLengthProblem)
	}

	in.Fields = nil
	in.Title = "Edited beside the shared legacy field"
	if _, err := store.Update(t.Context(), translation.ID, in, nil); err != nil {
		t.Fatalf("save with the source's shared legacy address: %v", err)
	}
	want := json.RawMessage(`{"website":"https://short.example/","shared_site":"` + sharedLong + `"}`)
	if got := storedFields(t, pool, translation.ID.String()); !sameJSONValue(t, got, want) {
		t.Fatalf("stored translation fields = %s, want the shared legacy address kept as %s", got, want)
	}
}

func TestSaveRefusesALongURLOfAnotherField(t *testing.T) {
	store, editor, pool := urlFieldsStore(t, model.URL("website"), model.URL("backup"))
	entry, err := store.Create(t.Context(), validInput("legacy-url-other-field", "en"), editor)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	long := hrefOfLength(2049)
	if _, err := pool.Exec(t.Context(), `UPDATE entries SET fields = $2::jsonb WHERE id = $1`, entry.ID, `{"website":"`+long+`"}`); err != nil {
		t.Fatalf("store the legacy field: %v", err)
	}

	in := validInput("legacy-url-other-field", "en")
	in.Fields = json.RawMessage(`{"backup":"` + long + `"}`)
	_, err = store.Update(t.Context(), entry.ID, in, nil)
	var ve content.ValidationError
	if !errors.As(err, &ve) || ve.Field != "fields.backup" || !strings.Contains(ve.Msg, linkLengthProblem) {
		t.Fatalf("copying the long address to another field error = %#v, want a fields.backup refusal saying %q", err, linkLengthProblem)
	}
}

func TestSaveDoesNotUseAHiddenURLFieldAsAnExemption(t *testing.T) {
	store, editor, pool := urlFieldsStore(t, model.URL("website"), model.URL("secret").AdminOnly())
	entry, err := store.Create(t.Context(), validInput("hidden-url-exemption", "en"), editor)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	long := hrefOfLength(2049)
	if _, err := pool.Exec(t.Context(), `UPDATE entries SET fields = $2::jsonb WHERE id = $1`, entry.ID, `{"secret":"`+long+`"}`); err != nil {
		t.Fatalf("store the hidden legacy field: %v", err)
	}
	writer := &auth.User{ID: editor.ID, Role: auth.RoleEditor, Scopes: map[auth.Capability]bool{auth.CapEntriesCreate: true, auth.CapEntriesEditAny: true}}
	in := validInput("hidden-url-exemption", "en")
	in.Fields = json.RawMessage(`{"website":"` + long + `"}`)
	_, err = store.Update(t.Context(), entry.ID, in, writer)
	var ve content.ValidationError
	if !errors.As(err, &ve) || ve.Field != "fields.website" || !strings.Contains(ve.Msg, linkLengthProblem) {
		t.Fatalf("guessing the hidden address in a public field error = %#v, want a fields.website refusal saying %q", err, linkLengthProblem)
	}

	in.Fields = json.RawMessage(`{"website":"` + long + `x"}`)
	_, err = store.Update(t.Context(), entry.ID, in, writer)
	if !errors.As(err, &ve) || ve.Field != "fields.website" || !strings.Contains(ve.Msg, linkLengthProblem) {
		t.Fatalf("guessing another long address error = %#v, want the same fields.website refusal saying %q", err, linkLengthProblem)
	}

	in.Fields = nil
	in.Title = "Edited beside the hidden legacy field"
	if _, err := store.Update(t.Context(), entry.ID, in, writer); err != nil {
		t.Fatalf("title edit beside the hidden legacy field for a writer without entries:read: %v", err)
	}
	if got, want := storedFields(t, pool, entry.ID.String()), json.RawMessage(`{"secret":"`+long+`"}`); !sameJSONValue(t, got, want) {
		t.Fatalf("stored fields after the title edit = %s, want the hidden legacy address kept as %s", got, want)
	}
}

func TestSaveKeepsALongURLUnderAFieldsOldKey(t *testing.T) {
	store, editor, pool := urlFieldsStore(t, model.URL("website").Was("legacy_site"))
	entry, err := store.Create(t.Context(), validInput("renamed-url-field", "en"), editor)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	long := hrefOfLength(2049)
	if _, err := pool.Exec(t.Context(), `UPDATE entries SET fields = $2::jsonb WHERE id = $1`, entry.ID, `{"legacy_site":"`+long+`"}`); err != nil {
		t.Fatalf("store the legacy field under its old key: %v", err)
	}

	in := validInput("renamed-url-field", "en")
	in.Title = "Edited beside the renamed legacy field"
	if _, err := store.Update(t.Context(), entry.ID, in, nil); err != nil {
		t.Fatalf("save with the long URL field under its old key: %v", err)
	}
	if got, want := storedFields(t, pool, entry.ID.String()), json.RawMessage(`{"website":"`+long+`"}`); !sameJSONValue(t, got, want) {
		t.Fatalf("stored fields after the save = %s, want the address moved to the current key as %s", got, want)
	}
}

func TestRestoreRevisionDoesNotDependOnAHiddenURLField(t *testing.T) {
	store, editor, pool := urlFieldsStore(t, model.URL("secret").AdminOnly())
	entry, err := store.Create(t.Context(), validInput("hidden-url-revision", "en"), editor)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	long := hrefOfLength(2049)
	if _, err := pool.Exec(t.Context(), `UPDATE entries SET fields = $2::jsonb WHERE id = $1`, entry.ID, `{"secret":"`+long+`"}`); err != nil {
		t.Fatalf("store the hidden legacy field: %v", err)
	}
	edit := validInput("hidden-url-revision", "en")
	edit.Title = "Edited after the legacy revision"
	if _, err := store.Update(t.Context(), entry.ID, edit, nil); err != nil {
		t.Fatalf("edit beside the hidden legacy field: %v", err)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE entries SET fields = '{}'::jsonb WHERE id = $1`, entry.ID); err != nil {
		t.Fatalf("clear the current hidden field: %v", err)
	}
	revisions, err := store.ListRevisions(t.Context(), entry.ID)
	if err != nil {
		t.Fatalf("list revisions: %v", err)
	}
	if len(revisions) != 1 {
		t.Fatalf("revision count = %d, want 1", len(revisions))
	}
	writer := &auth.User{ID: editor.ID, Role: auth.RoleEditor, Scopes: map[auth.Capability]bool{auth.CapEntriesCreate: true, auth.CapEntriesEditAny: true}}
	if _, err := store.RestoreRevision(t.Context(), entry.ID, revisions[0].ID, writer); err != nil {
		t.Fatalf("restore with a hidden long address error = %v, want it restored without a word about the address", err)
	}
	if got, want := storedFields(t, pool, entry.ID.String()), json.RawMessage(`{"secret":"`+long+`"}`); !sameJSONValue(t, got, want) {
		t.Fatalf("stored fields after the restore = %s, want %s", got, want)
	}
}

func TestSaveDoesNotUseASourceInTheTrashAsAnExemption(t *testing.T) {
	store, editor, pool := urlFieldsStore(t, model.URL("shared_site").NotTranslatable())
	if _, err := pool.Exec(t.Context(), `INSERT INTO languages (code, url_prefix) VALUES ('de', 'de') ON CONFLICT (code) DO NOTHING`); err != nil {
		t.Fatal(err)
	}
	source, err := store.Create(t.Context(), validInput("trashed-url-source", "en"), editor)
	if err != nil {
		t.Fatalf("create source: %v", err)
	}
	long := hrefOfLength(2049)
	if _, err := pool.Exec(t.Context(), `UPDATE entries SET fields = $2::jsonb, status = 'trash' WHERE id = $1`, source.ID, `{"shared_site":"`+long+`"}`); err != nil {
		t.Fatalf("put the source with its legacy field in the trash: %v", err)
	}
	for _, guess := range []string{long, long + "x"} {
		in := validInput("trashed-url-translation", "de")
		in.TranslationGroup = &source.TranslationGroup
		in.Fields = json.RawMessage(`{"shared_site":"` + guess + `"}`)
		_, err := store.Create(t.Context(), in, editor)
		var ve content.ValidationError
		if !errors.As(err, &ve) || ve.Field != "fields.shared_site" || !strings.Contains(ve.Msg, linkLengthProblem) {
			t.Fatalf("a translation with a long address (%d characters) error = %#v, want a fields.shared_site refusal saying %q", len(guess), err, linkLengthProblem)
		}
	}
}

func TestChangingTheTypeDoesNotAvoidTheLinkLimit(t *testing.T) {
	kind := func(key string, field model.Field) model.Type {
		return model.Type{Key: key, Label: key, Singular: key, Plural: key + "s", Icon: "box", URLPattern: "/" + key + "s/{slug}", ListColumns: []string{"title"}, Fields: []model.Field{field}}
	}
	m, err := model.New(kind("post", model.Textarea("website")), kind("place", model.URL("website")))
	if err != nil {
		t.Fatal(err)
	}
	pool := testdb.Open(t)
	store, editor := content.NewStore(pool, &testdb.Notifier{}).WithModel(m), &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor}
	in := validInput("url-from-text", "en")
	in.Fields = json.RawMessage(`{"website":"` + hrefOfLength(2049) + `"}`)
	entry, err := store.Create(t.Context(), in, editor)
	if err != nil {
		t.Fatalf("create with a long text: %v", err)
	}
	in.Type, in.Fields = "place", nil
	_, err = store.Update(t.Context(), entry.ID, in, nil)
	var ve content.ValidationError
	if !errors.As(err, &ve) || ve.Field != "fields.website" || !strings.Contains(ve.Msg, linkLengthProblem) {
		t.Fatalf("change to a type with a URL field error = %#v, want a fields.website refusal saying %q", err, linkLengthProblem)
	}
}

func TestImportKeepsLongLinks(t *testing.T) {
	store, _, _ := urlFieldStore(t)
	in := validInput("imported-long-links", "en")
	long := hrefOfLength(2049)
	in.Body = linkedTextBody(long)
	in.Fields = json.RawMessage(`{"website":"` + long + `"}`)
	if _, err := store.ImportEntries(t.Context(), []content.ImportEntry{{Input: in, Status: "draft"}}); err != nil {
		t.Fatalf("import with long links: %v", err)
	}
	list, err := store.ListAll(t.Context(), content.ListFilter{Type: "post", Limit: 1})
	if err != nil {
		t.Fatalf("list the import: %v", err)
	}
	if len(list) != 1 || !sameJSONValue(t, list[0].Body, in.Body) || !sameJSONValue(t, list[0].Fields, in.Fields) {
		t.Fatalf("imported body %s and fields %s, want the long links unchanged", list[0].Body, list[0].Fields)
	}
}
