package content_test

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"gocms/api/internal/content"
	"gocms/api/internal/testdb"
)

func TestListPage(t *testing.T) {
	pool := testdb.Open(t)
	store := content.NewStore(pool, &testdb.Notifier{})
	ctx := t.Context()
	if _, err := pool.Exec(ctx, `INSERT INTO languages (code, url_prefix) VALUES ('de', 'de') ON CONFLICT (code) DO NOTHING`); err != nil {
		t.Fatal(err)
	}
	ann, bob := uuid.New(), uuid.New()
	for _, u := range []struct {
		id          uuid.UUID
		name, shown string
	}{{ann, "Ann", "Ann A."}, {bob, "Bob", ""}} {
		if _, err := pool.Exec(ctx, `INSERT INTO users (id, email, name, display_name, role) VALUES ($1, $2, $3, $4, 'author')`,
			u.id, u.id.String()+"@example.test", u.name, u.shown); err != nil {
			t.Fatal(err)
		}
	}
	march := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	ids := map[string]uuid.UUID{}
	insert := func(slug, lang, status string, author *uuid.UUID, title string, updated time.Time, published, publishAt *time.Time) {
		t.Helper()
		ids[slug] = uuid.New()
		if _, err := pool.Exec(ctx, `INSERT INTO entries (id, type, slug, lang, translation_group, status, title, author_id,
			updated_at, created_at, published_at, publish_at) VALUES ($1, 'post', $2, $3, $4, $5, $6, $7, $8, $8, $9, $10)`,
			ids[slug], slug, lang, uuid.New(), status, title, author, updated, published, publishAt); err != nil {
			t.Fatalf("insert %s: %v", slug, err)
		}
	}
	at := func(month time.Month, day int) *time.Time {
		v := time.Date(2026, month, day, 12, 0, 0, 0, time.UTC)
		return &v
	}
	insert("a1", "en", "draft", &ann, "Charlie", *at(1, 10), nil, nil)
	insert("a2", "en", "published", &ann, "Alpha", *at(2, 10), at(3, 5), nil)
	insert("a3", "en", "scheduled", &ann, "Bravo", *at(3, 10), nil, at(3, 31))
	insert("b1", "en", "draft", &bob, "Delta", *at(4, 10), nil, nil)
	insert("orphan", "en", "draft", nil, "Echo", *at(5, 10), nil, nil)
	insert("de1", "de", "draft", &bob, "Foxtrot", *at(6, 10), nil, nil)

	tag, category := uuid.New(), uuid.New()
	if _, err := pool.Exec(ctx, `INSERT INTO terms (id, taxonomy, lang, slug, name, translation_group) VALUES
		($1, 'tag', 'en', 'go', 'Go', $1), ($2, 'category', 'en', 'news', 'News', $2)`, tag, category); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO entry_terms (entry_id, term_id) VALUES ($1, $3), ($2, $3), ($1, $4)`,
		ids["a1"], ids["b1"], tag, category); err != nil {
		t.Fatal(err)
	}

	slugs := func(list []content.Entry) []string {
		var out []string
		for _, e := range list {
			out = append(out, e.Slug)
		}
		return out
	}
	en := content.ListFilter{Lang: "en"}
	tests := []struct {
		name string
		f    content.ListFilter
		want []string // in order
	}{
		{"default sort is newest edit first", en, []string{"orphan", "b1", "a3", "a2", "a1"}},
		{"oldest edit first", content.ListFilter{Lang: "en", Sort: "updated_at"}, []string{"a1", "a2", "a3", "b1", "orphan"}},
		{"title", content.ListFilter{Lang: "en", Sort: "title"}, []string{"a2", "a3", "a1", "b1", "orphan"}},
		{"publish date, unpublished last", content.ListFilter{Author: &ann, Sort: "-publish_date"}, []string{"a3", "a2", "a1"}},
		{"author", content.ListFilter{Lang: "en", Author: &bob}, []string{"b1"}},
		{"author spans languages without lang", content.ListFilter{Author: &bob}, []string{"de1", "b1"}},
		{"tag", content.ListFilter{Tag: &tag}, []string{"b1", "a1"}},
		{"updated range", content.ListFilter{Lang: "en", UpdatedFrom: at(2, 10), UpdatedTo: at(4, 10)}, []string{"a3", "a2"}},
		{"publish month matches published and scheduled", content.ListFilter{PublishMonth: &march}, []string{"a3", "a2"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			list, err := store.ListAll(ctx, tt.f)
			if err != nil {
				t.Fatalf("ListAll: %v", err)
			}
			if got := slugs(list); !slices.Equal(got, tt.want) {
				t.Fatalf("slugs = %v, want %v", got, tt.want)
			}
		})
	}

	page, err := store.ListPage(ctx, content.ListFilter{Lang: "en", Status: "draft", Author: &ann, Limit: 1})
	if err != nil {
		t.Fatalf("ListPage: %v", err)
	}
	if got := slugs(page.Data); !slices.Equal(got, []string{"a1"}) {
		t.Fatalf("page slugs = %v, want [a1]", got)
	}
	if page.Total != 1 {
		t.Errorf("total = %d, want 1", page.Total)
	}
	wantStatus := map[string]int64{"draft": 1, "published": 1, "scheduled": 1, "private": 0, "trash": 0}
	for status, n := range wantStatus {
		if page.StatusCounts[status] != n {
			t.Errorf("status_counts = %v, want %v", page.StatusCounts, wantStatus)
			break
		}
	}
	// Drafts in English by any author: Ann 1, Bob 1, and one without an author.
	if len(page.AuthorCounts) != 3 {
		t.Fatalf("author_counts = %+v, want three authors", page.AuthorCounts)
	}
	byName := map[string]content.AuthorCount{}
	for _, a := range page.AuthorCounts {
		byName[a.Name] = a
	}
	if a := byName["Ann A."]; a.ID == nil || *a.ID != ann || a.Count != 1 {
		t.Errorf("Ann's count = %+v, want display name, her id and 1", a)
	}
	if a := byName["Bob"]; a.ID == nil || *a.ID != bob || a.Count != 1 {
		t.Errorf("Bob's count = %+v, want his name, id and 1", a)
	}
	if a := byName[""]; a.ID != nil || a.Count != 1 {
		t.Errorf("authorless count = %+v, want nil id and 1", a)
	}
	row := page.Data[0]
	if row.Author == nil || row.Author.Name != "Ann A." {
		t.Errorf("author = %+v, want Ann A.", row.Author)
	}
	if len(row.Tags) != 1 || row.Tags[0].ID != tag || row.Tags[0].Name != "Go" {
		t.Errorf("tags = %+v, want only the Go tag", row.Tags)
	}

	// Tag counts ignore the tag filter but honour the others; the category
	// on a1 is not a tag.
	if len(page.TagCounts) != 1 || page.TagCounts[0].ID != tag || page.TagCounts[0].Name != "Go" || page.TagCounts[0].Count != 1 {
		t.Errorf("tag_counts = %+v, want Go 1", page.TagCounts)
	}
	tagged, err := store.ListPage(ctx, content.ListFilter{Lang: "en", Tag: &tag})
	if err != nil {
		t.Fatalf("ListPage tag: %v", err)
	}
	if got := slugs(tagged.Data); !slices.Equal(got, []string{"b1", "a1"}) || tagged.Total != 2 {
		t.Errorf("tagged = %v of %d, want [b1 a1] of 2", got, tagged.Total)
	}
	if tagged.StatusCounts["draft"] != 2 || tagged.StatusCounts["published"] != 0 {
		t.Errorf("tagged status_counts = %v, want the tag filter applied", tagged.StatusCounts)
	}
	if len(tagged.AuthorCounts) != 2 {
		t.Errorf("tagged author_counts = %+v, want Ann and Bob", tagged.AuthorCounts)
	}
	if len(tagged.TagCounts) != 1 || tagged.TagCounts[0].Count != 2 {
		t.Errorf("tagged tag_counts = %+v, want Go 2", tagged.TagCounts)
	}

	// The category filter narrows the list, the counts and the row's categories.
	if len(row.Categories) != 1 || row.Categories[0].ID != category {
		t.Errorf("categories = %+v, want only News", row.Categories)
	}
	if len(page.CategoryCounts) != 1 || page.CategoryCounts[0].ID != category || page.CategoryCounts[0].Count != 1 {
		t.Errorf("category_counts = %+v, want News 1", page.CategoryCounts)
	}
	inNews, err := store.ListPage(ctx, content.ListFilter{Lang: "en", Category: &category})
	if err != nil {
		t.Fatalf("ListPage category: %v", err)
	}
	if got := slugs(inNews.Data); !slices.Equal(got, []string{"a1"}) || inNews.Total != 1 {
		t.Errorf("in News = %v of %d, want [a1] of 1", got, inNews.Total)
	}
	if inNews.StatusCounts["draft"] != 1 || len(inNews.TagCounts) != 1 || inNews.TagCounts[0].Count != 1 {
		t.Errorf("in News counts = %v %+v, want the category filter applied", inNews.StatusCounts, inNews.TagCounts)
	}
	if len(inNews.CategoryCounts) != 1 {
		t.Errorf("in News category_counts = %+v, want News still offered", inNews.CategoryCounts)
	}
	// A tag id given as the category matches nothing: the filter only takes
	// category terms.
	tagAsCategory, err := store.ListPage(ctx, content.ListFilter{Lang: "en", Category: &tag})
	if err != nil {
		t.Fatalf("ListPage tag as category: %v", err)
	}
	if len(tagAsCategory.Data) != 0 || tagAsCategory.Total != 0 {
		t.Errorf("tag as category = %v of %d, want none", slugs(tagAsCategory.Data), tagAsCategory.Total)
	}

	unfiltered, err := store.ListPage(ctx, content.ListFilter{Lang: "en", Limit: 2})
	if err != nil {
		t.Fatalf("ListPage: %v", err)
	}
	if len(unfiltered.Data) != 2 || unfiltered.Total != 5 {
		t.Errorf("got %d rows of total %d, want 2 of 5", len(unfiltered.Data), unfiltered.Total)
	}

	var v content.ValidationError
	if _, err := store.ListPage(ctx, content.ListFilter{Sort: "title; DROP TABLE entries"}); !errors.As(err, &v) || v.Field != "sort" {
		t.Errorf("unknown sort = %v, want ValidationError on sort", err)
	}
}

// TestListPageScheduledAtSort checks the schedule window ordering: a live
// entry's scheduled change sorts by its draft time, not its old publish date,
// so a post scheduled sooner is not pushed past the page limit.
func TestListPageScheduledAtSort(t *testing.T) {
	pool := testdb.Open(t)
	store := content.NewStore(pool, &testdb.Notifier{})
	ctx := t.Context()
	base := time.Date(2030, 6, 10, 12, 0, 0, 0, time.UTC)
	insert := func(slug, status string, published, publishAt *time.Time) uuid.UUID {
		t.Helper()
		id := uuid.New()
		if _, err := pool.Exec(ctx, `INSERT INTO entries (id, type, slug, lang, translation_group, status, title, published_at, publish_at)
			VALUES ($1, 'post', $2, 'en', $3, $4, $2, $5, $6)`, id, slug, uuid.New(), status, published, publishAt); err != nil {
			t.Fatalf("insert %s: %v", slug, err)
		}
		return id
	}
	change := func(id uuid.UUID, slug string, at time.Time) {
		t.Helper()
		if _, err := pool.Exec(ctx, `INSERT INTO entry_drafts (entry_id, type, slug, lang, title, publish_at)
			VALUES ($1, 'post', $2, 'en', $2, $3)`, id, slug, at); err != nil {
			t.Fatalf("draft %s: %v", slug, err)
		}
	}
	old := base.AddDate(-1, 0, 0)
	for i, slug := range []string{"old1", "old2", "old3"} {
		change(insert(slug, "published", &old, nil), slug, base.AddDate(0, 0, 4).Add(time.Duration(i)*time.Hour))
	}
	tomorrow := base.AddDate(0, 0, 1)
	insert("new-tomorrow", "scheduled", nil, &tomorrow)
	later := base.AddDate(0, 0, 2)
	insert("new-later", "scheduled", nil, &later)

	from, to := base, base.AddDate(0, 0, 7)
	page, err := store.ListPage(ctx, content.ListFilter{Lang: "en", PublishFrom: &from, PublishTo: &to, Sort: "scheduled_at", Limit: 3})
	if err != nil {
		t.Fatalf("ListPage: %v", err)
	}
	var got []string
	for _, e := range page.Data {
		got = append(got, e.Slug)
	}
	if want := []string{"new-tomorrow", "new-later", "old1"}; !slices.Equal(got, want) {
		t.Fatalf("slugs = %v, want %v", got, want)
	}
	if page.Total != 5 {
		t.Errorf("total = %d, want 5", page.Total)
	}
}
