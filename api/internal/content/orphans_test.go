package content_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"

	"gocms/api/internal/content"
	"gocms/api/internal/deploy"
	"gocms/api/internal/model"
	"gocms/api/internal/releases"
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
	want := content.OrphanedField{Type: "event", Key: "memo", Entries: 1, Values: 2}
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

func TestPruneWorksInBatches(t *testing.T) {
	f := newFieldsFixture(t)
	const published = 101
	items := []content.ImportEntry{{Input: event("draft", "en", `{"venue":"Hall","memo":"x"}`), Status: "draft"}}
	for i := range published {
		items = append(items, content.ImportEntry{Input: event(fmt.Sprintf("live-%d", i), "en", `{"venue":"Hall","memo":"x"}`), Status: "published"})
	}
	if _, err := f.declaring(t, model.Text("venue"), model.Text("memo")).ImportEntries(t.Context(), items); err != nil {
		t.Fatal(err)
	}
	f.notify.Reset()
	m, err := model.New(model.Type{Key: "event", Label: "Events", Singular: "event", Plural: "events", Icon: "box", ListColumns: []string{"title"},
		Fields: []model.Field{model.Text("place").Was("venue")}})
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	store := content.NewStore(f.pool, deploy.NotifierFunc(func(ctx context.Context, tx pgx.Tx, tags []string) error {
		if calls++; calls == 2 {
			return errors.New("the queue is down")
		}
		return f.notify.PublicContentChangedTx(ctx, tx, tags)
	})).WithModel(m)
	left := func() (memos, venues int) {
		t.Helper()
		if err := f.pool.QueryRow(t.Context(), `SELECT count(*) FILTER (WHERE fields ? 'memo'), count(*) FILTER (WHERE fields ? 'venue') FROM entries`).Scan(&memos, &venues); err != nil {
			t.Fatal(err)
		}
		return memos, venues
	}

	gone := content.OrphanedField{Type: "event", Key: "memo", Entries: 100, Values: 100}
	if got, err := store.PruneOrphanedFields(t.Context()); err == nil || len(got) != 1 || got[0] != gone {
		t.Errorf("prune with a failing notifier = %+v, %v, want its error and %+v from the first batch", got, err, gone)
	}
	if memos, _ := left(); memos != 2 {
		t.Errorf("memos after the second batch failed = %d, want its 2 kept and the first 100 gone", memos)
	}
	if _, err := store.PruneOrphanedFields(t.Context()); err != nil {
		t.Fatal(err)
	}
	if memos, venues := left(); memos != 0 || venues != len(items) {
		t.Errorf("after pruning again %d memos and %d venues are left, want 0 and %d: place was venue", memos, venues, len(items))
	}

	rows, err := f.pool.Query(t.Context(), `SELECT 'entry:' || id FROM entries WHERE status = 'published' ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	want, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	if got := slices.Sorted(slices.Values(f.notify.Tags())); !slices.Equal(got, want) {
		t.Errorf("notified %d tags, want each of the %d published entries once and not the draft", len(got), published)
	}
}

// Another prune can remove a value between the count and the batch that holds it.
func TestPruneCountsWhatItRemoved(t *testing.T) {
	f := newFieldsFixture(t)
	var items []content.ImportEntry
	for i := range 101 {
		items = append(items, content.ImportEntry{Input: event(fmt.Sprintf("live-%d", i), "en", `{"memo":"x"}`), Status: "published"})
	}
	if _, err := f.declaring(t, model.Text("memo")).ImportEntries(t.Context(), items); err != nil {
		t.Fatal(err)
	}
	m, err := model.New(model.Type{Key: "event", Label: "Events", Singular: "event", Plural: "events", Icon: "box", ListColumns: []string{"title"}})
	if err != nil {
		t.Fatal(err)
	}
	store := content.NewStore(f.pool, deploy.NotifierFunc(func(ctx context.Context, _ pgx.Tx, _ []string) error {
		// The last entry by id is in the second batch, which has no lock yet.
		_, err := f.pool.Exec(ctx, `UPDATE entries SET fields = fields - 'memo' WHERE id = (SELECT id FROM entries ORDER BY id DESC LIMIT 1)`)
		return err
	})).WithModel(m)

	want := content.OrphanedField{Type: "event", Key: "memo", Entries: 100, Values: 100}
	if got, err := store.PruneOrphanedFields(t.Context()); err != nil || len(got) != 1 || got[0] != want {
		t.Errorf("pruned = %+v, %v, want %+v", got, err, want)
	}
}

func TestPruneTakesReleasesAndKeepsRevisions(t *testing.T) {
	f := newFieldsFixture(t)
	before := f.declaring(t, model.Text("venue"), model.Text("memo"))
	e := before.create(t, event("kept", "en", `{"memo":"x"}`))
	pins := releases.NewStore(f.pool, before.Store)
	release, err := pins.Create(t.Context(), "Kept", f.editor)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := pins.AddEntry(t.Context(), release.ID, e.ID, f.editor); err != nil {
		t.Fatal(err)
	}
	before.save(t, e.ID, event("kept", "en", `{"venue":"Hall"}`))
	wantFields(t, "stored fields before pruning", f.stored(t, "kept"), `{"venue":"Hall","memo":"x"}`)

	want := content.OrphanedField{Type: "event", Key: "memo", Entries: 1, Values: 2}
	if got, err := f.declaring(t, model.Text("venue")).PruneOrphanedFields(t.Context()); err != nil || len(got) != 1 || got[0] != want {
		t.Fatalf("pruned = %+v, %v, want %+v", got, err, want)
	}
	wantFields(t, "stored fields after pruning", f.stored(t, "kept"), `{"venue":"Hall"}`)
	for table, want := range map[string]bool{"entry_revisions": true, "release_entries": false} {
		var got bool
		if err := f.pool.QueryRow(t.Context(), `SELECT EXISTS (SELECT 1 FROM `+table+` WHERE entry_id = $1 AND fields ? 'memo')`, e.ID).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("%s holds the memo after pruning = %v, want %v", table, got, want)
		}
	}
}
