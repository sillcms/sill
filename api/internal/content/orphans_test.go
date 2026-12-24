package content_test

import (
	"encoding/json"
	"testing"

	"gocms/api/internal/content"
	"gocms/api/internal/model"
	"gocms/api/internal/testdb"
)

// renamed is the store after a code change that renames venue to place and
// drops the memo field.
func (f fieldsFixture) renamed(t *testing.T) (before, after fieldsFixture) {
	t.Helper()
	with := func(fields ...model.Field) fieldsFixture {
		m, err := model.New(model.Type{Key: "event", Label: "Events", Singular: "event", Plural: "events", Icon: "box", ListColumns: []string{"title"}, Fields: fields})
		if err != nil {
			t.Fatal(err)
		}
		out := f
		out.Store = content.NewStore(f.pool, &testdb.Notifier{}).WithModel(m)
		return out
	}
	return with(model.Text("venue").Required().Unique(), model.Text("memo")), with(model.Text("place").Required().Unique().Was("venue"))
}

func (f fieldsFixture) stored(t *testing.T, slug string) json.RawMessage {
	t.Helper()
	var raw json.RawMessage
	if err := f.pool.QueryRow(t.Context(), `SELECT fields FROM entries WHERE slug = $1`, slug).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestRenamedFieldKeepsItsValue(t *testing.T) {
	before, after := newFieldsFixture(t).renamed(t)
	e := before.create(t, event("renamed", "en", `{"venue":"Hall","memo":"x"}`))
	got, err := after.Get(t.Context(), e.ID)
	if err != nil {
		t.Fatal(err)
	}
	wantFields(t, "fields after the rename", got.Fields, `{"place":"Hall"}`)

	_, err = after.Create(t.Context(), event("same-place", "en", `{"place":"Hall"}`), after.editor)
	wantRefused(t, "value an entry has under the old key", err, "fields.place", "already used")

	after.save(t, e.ID, event("renamed", "en", ""))
	wantFields(t, "stored fields after a save", after.stored(t, "renamed"), `{"place":"Hall","memo":"x"}`)
}

func TestOrphanedFields(t *testing.T) {
	before, after := newFieldsFixture(t).renamed(t)
	draft := before.publish(t, before.create(t, event("one", "en", `{"venue":"Hall","memo":"x"}`)))
	before.save(t, draft.ID, event("one", "en", `{"memo":"y"}`))
	before.create(t, event("two", "en", `{"venue":"Barn"}`))

	if got, err := before.OrphanedFields(t.Context()); err != nil || len(got) != 0 {
		t.Errorf("orphans while both fields are declared = %+v, %v, want none", got, err)
	}
	want := content.OrphanedField{Type: "event", Key: "memo", Entries: 1}
	got, err := after.OrphanedFields(t.Context())
	if err != nil || len(got) != 1 || got[0] != want {
		t.Fatalf("orphans = %+v, %v, want %+v; the renamed venue is not one", got, err, want)
	}
	wantFields(t, "stored fields after listing", after.stored(t, "one"), `{"venue":"Hall","memo":"x"}`)

	if got, err = after.PruneOrphanedFields(t.Context()); err != nil || len(got) != 1 || got[0] != want {
		t.Fatalf("pruned = %+v, %v, want %+v", got, err, want)
	}
	wantFields(t, "stored fields after pruning", after.stored(t, "one"), `{"venue":"Hall"}`)
	if got, err = after.OrphanedFields(t.Context()); err != nil || len(got) != 0 {
		t.Errorf("orphans after pruning = %+v, %v, want none, the working draft included", got, err)
	}
}

func TestPruneClearsSearchText(t *testing.T) {
	f := newFieldsFixture(t)
	before := f.declaring(t, model.Text("venue").Searchable())
	before.publish(t, before.create(t, event("pruned", "en", `{"venue":"Zanzibar"}`)))
	if _, err := f.declaring(t).PruneOrphanedFields(t.Context()); err != nil {
		t.Fatal(err)
	}
	var text string
	if err := f.pool.QueryRow(t.Context(), `SELECT fields_text FROM entries WHERE slug = 'pruned'`).Scan(&text); err != nil {
		t.Fatal(err)
	}
	if text != "" {
		t.Errorf("search text after pruning = %q, want none", text)
	}
}
