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
	for _, kind := range []string{"text mark", "button", "column button", "card", "section button", "answer mark"} {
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
	post := model.Type{Key: "post", Label: "post", Singular: "post", Plural: "posts", Icon: "box", URLPattern: "/posts/{slug}", ListColumns: []string{"title"}, Fields: []model.Field{model.URL("website")}}
	m, err := model.New(post)
	if err != nil {
		t.Fatal(err)
	}
	pool := testdb.Open(t)
	return content.NewStore(pool, &testdb.Notifier{}).WithModel(m), &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor}, pool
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

	in.Fields = json.RawMessage(`{"website":"` + long + `b"}`)
	_, err = store.Update(t.Context(), entry.ID, in, nil)
	var ve content.ValidationError
	if !errors.As(err, &ve) || ve.Field != "fields.website" || !strings.Contains(ve.Msg, linkLengthProblem) {
		t.Fatalf("save with a changed long URL field error = %#v, want a fields.website refusal saying %q", err, linkLengthProblem)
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
