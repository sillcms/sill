package globals_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"gocms/api/internal/globals"
	"gocms/api/internal/testdb"
)

func uniqueKey(prefix string) string {
	return prefix + "_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:10]
}

func raw(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

func TestPublicFallsBackToTheDefaultLanguageAndHidesPrivateFields(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	if _, err := pool.Exec(ctx, `INSERT INTO languages (code, url_prefix, direction) VALUES ('he', 'he', 'rtl') ON CONFLICT (code) DO NOTHING`); err != nil {
		t.Fatalf("add he: %v", err)
	}
	notifier := &testdb.Notifier{}
	store := globals.NewStore(pool, notifier)

	footer := uniqueKey("footer")
	private := uniqueKey("private")
	g, err := store.Create(ctx, globals.Input{Key: footer, Label: "Footer", Type: globals.TypeLongText,
		Values: map[string]json.RawMessage{"en": raw("English footer"), "he": raw("כותרת תחתונה")}})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	t.Cleanup(func() { _, _ = store.Delete(t.Context(), g.ID) })
	hidden := false
	p, err := store.Create(ctx, globals.Input{Key: private, Label: "Private", Type: globals.TypeText, Public: &hidden,
		Values: map[string]json.RawMessage{"en": raw("secret")}})
	if err != nil {
		t.Fatalf("create private: %v", err)
	}
	t.Cleanup(func() { _, _ = store.Delete(t.Context(), p.ID) })

	if calls := notifier.Calls(); len(calls) != 2 || !slices.Equal(calls[0], []string{"site"}) {
		t.Fatalf("notifier calls = %v, want one site purge per write", calls)
	}

	he, found, err := store.Public(ctx, "he")
	if err != nil || !found {
		t.Fatalf("public he: %v", err)
	}
	if got := string(he[footer]); got != `"כותרת תחתונה"` {
		t.Fatalf("he footer = %s", got)
	}
	if _, ok := he[private]; ok {
		t.Fatalf("private global reached the public values: %v", he)
	}

	// Hebrew loses its value: the default language's value shows instead.
	if _, err := store.Update(ctx, g.ID, globals.Input{Label: "Footer", Type: globals.TypeLongText,
		Values: map[string]json.RawMessage{"en": raw("English footer"), "he": raw("")}}); err != nil {
		t.Fatalf("update: %v", err)
	}
	he, found, err = store.Public(ctx, "he")
	if err != nil || !found {
		t.Fatalf("public he: %v", err)
	}
	if got := string(he[footer]); got != `"English footer"` {
		t.Fatalf("he footer after removing its value = %s, want the English one", got)
	}
	if _, found, err := store.Public(ctx, "zz"); err != nil || found {
		t.Fatalf("unknown language found = %v err %v, want not found", found, err)
	}
}

func TestValidation(t *testing.T) {
	pool := testdb.Open(t)
	store := globals.NewStore(pool, &testdb.Notifier{})
	tests := []struct {
		name  string
		in    globals.Input
		field string
	}{
		{"bad key", globals.Input{Key: "Phone Number", Label: "Phone", Type: globals.TypeText}, "key"},
		{"no label", globals.Input{Key: uniqueKey("a"), Label: " ", Type: globals.TypeText}, "label"},
		{"bad type", globals.Input{Key: uniqueKey("a"), Label: "A", Type: "html"}, "type"},
		{"unknown language", globals.Input{Key: uniqueKey("a"), Label: "A", Type: globals.TypeText,
			Values: map[string]json.RawMessage{"xx": raw("x")}}, "values"},
		{"text value not a string", globals.Input{Key: uniqueKey("a"), Label: "A", Type: globals.TypeText,
			Values: map[string]json.RawMessage{"en": raw(5)}}, "values.en"},
		{"script link", globals.Input{Key: uniqueKey("a"), Label: "A", Type: globals.TypeLink,
			Values: map[string]json.RawMessage{"en": raw(globals.Link{Label: "x", Href: "javascript:alert(1)"})}}, "values.en"},
		{"protocol-relative link in a list", globals.Input{Key: uniqueKey("a"), Label: "A", Type: globals.TypeLinks,
			Values: map[string]json.RawMessage{"en": raw([]globals.Link{{Label: "x", Href: "//evil.example"}})}}, "values.en"},
		{"image outside media", globals.Input{Key: uniqueKey("a"), Label: "A", Type: globals.TypeImage,
			Values: map[string]json.RawMessage{"en": raw(globals.Image{Src: "https://evil.example/x.png"})}}, "values.en"},
		{"link address over the limit", globals.Input{Key: uniqueKey("a"), Label: "A", Type: globals.TypeLink,
			Values: map[string]json.RawMessage{"en": raw(globals.Link{Label: "x", Href: address(2049)})}}, "values.en"},
		{"link address over the limit in a list", globals.Input{Key: uniqueKey("a"), Label: "A", Type: globals.TypeLinks,
			Values: map[string]json.RawMessage{"en": raw([]globals.Link{{Label: "x", Href: "/x"}, {Label: "y", Href: address(2049)}})}}, "values.en"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := store.Create(t.Context(), tt.in)
			var ve globals.ValidationError
			if !errors.As(err, &ve) || ve.Field != tt.field {
				t.Fatalf("err = %v, want a validation error on %s", err, tt.field)
			}
		})
	}
}

// address is a site path of n characters, more than n bytes.
func address(n int) string { return "/" + strings.Repeat("é", n-1) }

func TestLinkAddressLimitLeavesStoredAddressesAlone(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	store := globals.NewStore(pool, &testdb.Notifier{})
	for _, typ := range []string{globals.TypeLink, globals.TypeLinks} {
		t.Run(typ, func(t *testing.T) {
			value := func(href string) json.RawMessage {
				link := globals.Link{Label: "Book", Href: href}
				if typ == globals.TypeLinks {
					return raw([]globals.Link{link})
				}
				return raw(link)
			}
			g, err := store.Create(ctx, globals.Input{Key: uniqueKey("booking"), Label: "Booking", Type: typ,
				Values: map[string]json.RawMessage{"en": value(address(2048))}})
			if err != nil {
				t.Fatalf("create with 2,048 characters: %v", err)
			}
			t.Cleanup(func() { _, _ = store.Delete(context.Background(), g.ID) })

			long := value(address(3000))
			if _, err := pool.Exec(ctx, `UPDATE globals SET "values" = jsonb_build_object('en', $2::jsonb) WHERE id = $1`, g.ID, long); err != nil {
				t.Fatalf("store a longer address: %v", err)
			}
			saved, err := store.Update(ctx, g.ID, globals.Input{Label: "Book a visit", Type: typ, Values: map[string]json.RawMessage{"en": long}})
			if err != nil || saved.Label != "Book a visit" {
				t.Fatalf("save with the stored address = %q, %v, want the new label", saved.Label, err)
			}
			if values, _, err := store.Public(ctx, "en"); err != nil || !strings.Contains(string(values[g.Key]), address(3000)) {
				t.Fatalf("public value lost the stored address: %v", err)
			}
			_, err = store.Update(ctx, g.ID, globals.Input{Label: "Booking", Type: typ, Values: map[string]json.RawMessage{"en": value(address(2999))}})
			if ve, ok := errors.AsType[globals.ValidationError](err); !ok || ve.Field != "values.en" {
				t.Fatalf("another long address: err = %v, want a validation error on values.en", err)
			}
		})
	}
}

func TestUsageFindsBodiesAndDraftsThatInsertTheGlobal(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	store := globals.NewStore(pool, &testdb.Notifier{})
	key := uniqueKey("phone")
	body := func(k string) string {
		return `[{"_type":"block","_key":"b","markDefs":[],"children":[{"_type":"span","text":"phone","marks":[]},
			{"_type":"global","_key":"g","key":"` + k + `"}]}]`
	}
	insert := func(slug, status, b string) uuid.UUID {
		t.Helper()
		id := uuid.New()
		if _, err := pool.Exec(ctx, `INSERT INTO entries (id, type, slug, lang, translation_group, status, title, body)
			VALUES ($1, 'page', $2, 'en', $3, $4, $2, $5)`, id, slug, uuid.New(), status, b); err != nil {
			t.Fatalf("insert %s: %v", slug, err)
		}
		return id
	}
	uses := insert("uses-it", "published", body(key))
	insert("other-key", "published", body(key+"x"))
	insert("trashed", "trash", body(key))
	insert("unused-definition", "published", `[{"_type":"block","_key":"b","markDefs":[{"_type":"global","_key":"g","key":"`+key+`"}],
		"children":[{"_type":"span","text":"no reference","marks":[]}]}]`)
	drafted := insert("draft-uses-it", "published", `[]`)
	if _, err := pool.Exec(ctx, `INSERT INTO entry_drafts (entry_id, type, slug, lang, title, body)
		VALUES ($1, 'page', 'draft-uses-it', 'en', 'draft', $2)`, drafted, body(key)); err != nil {
		t.Fatalf("insert draft: %v", err)
	}

	got, err := store.Usage(ctx, key)
	if err != nil {
		t.Fatalf("usage: %v", err)
	}
	ids := []uuid.UUID{}
	for _, u := range got {
		ids = append(ids, u.ID)
	}
	if len(ids) != 2 || !slices.Contains(ids, uses) || !slices.Contains(ids, drafted) {
		t.Fatalf("usage = %+v, want the published body and the draft only", got)
	}
}
