package content_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"gocms/api/internal/content"
	"gocms/api/internal/model"
	"gocms/api/internal/testdb"
)

func sortModel(t *testing.T) *model.Model {
	t.Helper()
	m, err := model.New(
		model.Type{Key: "post", Label: "Posts", Singular: "post", Plural: "posts", Icon: "box", ListColumns: []string{"title"}},
		model.Type{Key: "event", Label: "Events", Singular: "event", Plural: "events", Icon: "box", ListColumns: []string{"title"}, Fields: []model.Field{
			model.Text("place").Sortable().Was("venue", "hall"),
			model.Number("seats").Sortable(),
			model.Date("starts_on").Sortable(),
			model.DateTime("doors").Sortable(),
			model.Boolean("free").Sortable(),
			model.Select("level", model.Option{Value: "z_intro", Label: "Introduction"}, model.Option{Value: "a_expert", Label: "Expert"}).Default("a_expert").Sortable(),
			model.Text("notes"),
		}},
	)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestListSortsByCustomField(t *testing.T) {
	pool := testdb.Open(t)
	store := content.NewStore(pool, &testdb.Notifier{}).WithModel(sortModel(t))
	ctx := t.Context()
	insert := func(id byte, slug, typ, fields string) {
		t.Helper()
		if _, err := pool.Exec(ctx, `INSERT INTO entries (id, type, slug, lang, translation_group, status, title, fields)
			VALUES ($1, $2, $3, 'en', $4, 'draft', $3, $5)`, uuid.UUID{15: id}, typ, slug, uuid.New(), fields); err != nil {
			t.Fatal(err)
		}
	}
	// 100 and 20 tell numbers from text, b's time is the earliest although its text is not, and c was
	// not saved since both renames.
	insert(1, "a", "event", `{"place":"Hall","seats":100,"starts_on":"2027-03-01","doors":"2027-03-01T09:00:00Z","free":true,"level":"z_intro"}`)
	insert(2, "b", "event", `{"place":"Barn","seats":20,"starts_on":"2027-01-01","doors":"2027-03-01T10:00:00+02:00","free":false}`)
	insert(3, "c", "event", `{"hall":"Attic","venue":"Dome","seats":3.5,"starts_on":"2027-02-01","doors":"2027-03-01T08:30:00Z","level":null}`)
	insert(4, "none1", "event", `{}`)
	insert(5, "none2", "event", `{"place":null,"doors":"soon"}`)
	insert(6, "post", "post", `{}`)

	list := func(f content.ListFilter) []string {
		t.Helper()
		entries, err := store.ListAll(ctx, f)
		if err != nil {
			t.Fatalf("list by %s: %v", f.Sort, err)
		}
		var slugs []string
		for _, e := range entries {
			slugs = append(slugs, e.Slug)
		}
		return slugs
	}
	for _, tc := range []struct{ sort, want string }{
		{"fields.place", "b c a none1 none2"},
		{"-fields.place", "a c b none1 none2"},
		{"fields.seats", "c b a none1 none2"},
		{"-fields.seats", "a b c none1 none2"},
		{"fields.starts_on", "b c a none1 none2"},
		{"fields.doors", "b c a none1 none2"},
		{"-fields.doors", "a c b none1 none2"},
		{"fields.free", "b a c none1 none2"},
		// In the order of the options, with the default for an entry that has no value of its own.
		{"fields.level", "a b none1 none2 c"},
	} {
		if got := strings.Join(list(content.ListFilter{Type: "event", Sort: tc.sort}), " "); got != tc.want {
			t.Errorf("sort=%s lists %s, want %s", tc.sort, got, tc.want)
		}
	}

	if got := strings.Join(list(content.ListFilter{Type: "event", Sort: "fields.seats", TextBytes: 1 << 20}), " "); got != "c b a none1 none2" {
		t.Errorf("text-limited sort by seats lists %s, want c b a none1 none2", got)
	}
	_ = list(content.ListFilter{Type: "event", Sort: "fields.doors", TextBytes: 1 << 20})
	_ = list(content.ListFilter{Type: "event", Sort: "scheduled_at", TextBytes: 1 << 20})

	var paged []string
	for offset := range 5 {
		paged = append(paged, list(content.ListFilter{Type: "event", Sort: "-fields.free", Limit: 1, Offset: offset})...)
	}
	if want := []string{"a", "b", "c", "none1", "none2"}; !slices.Equal(paged, want) {
		t.Errorf("one entry per page lists %v, want %v", paged, want)
	}

	for _, f := range []content.ListFilter{
		{Type: "event", Sort: "fields.notes"},
		{Type: "event", Sort: "fields.venue"},
		{Type: "event", Sort: "starts_on"},
		{Type: "event", Sort: "fields.place, id; DROP TABLE entries"},
		{Type: "post", Sort: "fields.place"},
		{Sort: "fields.place"},
	} {
		_, err := store.ListAll(ctx, f)
		wantRefused(t, "type "+f.Type+" sort "+f.Sort, err, "sort", "sort must be one of")
	}
}

func TestListWithoutTrash(t *testing.T) {
	pool := testdb.Open(t)
	store := content.NewStore(pool, &testdb.Notifier{})
	ctx := t.Context()
	for slug, status := range map[string]string{"kept": "draft", "gone": "trash"} {
		if _, err := pool.Exec(ctx, `INSERT INTO entries (id, type, slug, lang, translation_group, status, title)
			VALUES ($2, 'post', $1, 'en', $2, $3, $1)`, slug, uuid.New(), status); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		inTrash bool
		want    string
	}{{false, "kept"}, {true, "gone"}} {
		page, err := store.ListPage(ctx, content.ListFilter{InTrash: &tc.inTrash})
		if err != nil {
			t.Fatal(err)
		}
		if page.Total != 1 || len(page.Data) != 1 || page.Data[0].Slug != tc.want {
			t.Errorf("in trash %v lists %d entries %+v, want only %s", tc.inTrash, page.Total, page.Data, tc.want)
		}
	}
}
