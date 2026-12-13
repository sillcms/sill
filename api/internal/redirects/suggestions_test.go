package redirects

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"gocms/api/internal/testdb"
)

func insertPublishedEntry(t *testing.T, pool *pgxpool.Pool, typ, slug, lang string) {
	t.Helper()
	id := uuid.New()
	if _, err := pool.Exec(context.Background(), `INSERT INTO entries
		(id, type, slug, lang, translation_group, title, status, published_at)
		VALUES ($1, $2, $3, $4, $1, $3, 'published', now())`, id, typ, slug, lang); err != nil {
		t.Fatalf("insert published entry %s: %v", slug, err)
	}
}

func insertNotFoundPath(t *testing.T, pool *pgxpool.Pool, path string, hits int64) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), `INSERT INTO not_found_log (path, hits) VALUES ($1, $2)
		ON CONFLICT (path) DO UPDATE SET hits = EXCLUDED.hits`, path, hits); err != nil {
		t.Fatalf("insert not-found path %s: %v", path, err)
	}
}

func findSuggestion(t *testing.T, list []Suggestion, path string) Suggestion {
	t.Helper()
	for _, suggestion := range list {
		if suggestion.Path == path {
			return suggestion
		}
	}
	t.Fatalf("suggestion for %s missing from %+v", path, list)
	return Suggestion{}
}

func TestSuggestionsRankedBySlugSimilarity(t *testing.T) {
	pool := testPool(t)
	base := token()
	missing := "alpha-" + base + "-abcdef"
	closest := "alpha-" + base + "-abcde"
	second := "alpha-" + base + "-abcd"
	third := "alpha-" + base + "-abc"
	far := "alpha-" + base + "-zzz"
	for _, slug := range []string{far, third, second, closest} {
		insertPublishedEntry(t, pool, "post", slug, "en")
	}
	path := "/blog/" + missing + "/"
	insertNotFoundPath(t, pool, path, 900000001)

	store := NewStore(pool, &testdb.Notifier{})
	list, err := store.Suggestions(context.Background(), 50)
	if err != nil {
		t.Fatalf("Suggestions: %v", err)
	}
	got := findSuggestion(t, list, path)
	want := []string{"/blog/" + closest + "/", "/blog/" + second + "/", "/blog/" + third + "/"}
	if len(got.SuggestedTargets) != len(want) {
		t.Fatalf("suggested targets = %#v, want %#v", got.SuggestedTargets, want)
	}
	for i := range want {
		if got.SuggestedTargets[i] != want[i] {
			t.Fatalf("suggested targets = %#v, want %#v", got.SuggestedTargets, want)
		}
		if got.Suggestions[i] != (SuggestedTarget{Target: want[i], Reason: ReasonCloseMatch}) {
			t.Fatalf("suggestions = %#v, want %q as a close match", got.Suggestions, want[i])
		}
	}
}

func TestSuggestionsSkipIgnoredPathsAndUnrelatedEntries(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	base := token()
	insertPublishedEntry(t, pool, "post", "gamma-"+base+"-launch-notes", "en")
	insertPublishedEntry(t, pool, "post", "zz"+base, "en")
	path := "/blog/launch-" + base + "-qq/"
	ignored := "/blog/ignored-" + base + "/"
	insertNotFoundPath(t, pool, path, 900000003)
	insertNotFoundPath(t, pool, ignored, 900000004)
	store := NewStore(pool, &testdb.Notifier{})
	if err := store.IgnoreNotFound(ctx, ignored); err != nil {
		t.Fatalf("ignore: %v", err)
	}

	list, err := store.Suggestions(ctx, 100)
	if err != nil {
		t.Fatalf("Suggestions: %v", err)
	}
	for _, suggestion := range list {
		if suggestion.Path == ignored {
			t.Fatalf("ignored path %s was suggested", ignored)
		}
	}
	got := findSuggestion(t, list, path)
	want := SuggestedTarget{Target: "/blog/gamma-" + base + "-launch-notes/", Reason: ReasonSimilarWords}
	for _, s := range got.Suggestions {
		if s.Target == "/blog/zz"+base+"/" {
			t.Fatalf("suggestions = %#v, want the unrelated entry left out", got.Suggestions)
		}
	}
	if len(got.Suggestions) == 0 || got.Suggestions[0] != want {
		t.Fatalf("suggestions = %#v, want first %#v", got.Suggestions, want)
	}
}

func TestSuggestionsUseTheNotFoundPathLanguage(t *testing.T) {
	pool := testPool(t)
	lang := "d" + token()
	if _, err := pool.Exec(context.Background(), `INSERT INTO languages (code, url_prefix, is_default, active)
		VALUES ($1, $1, false, true)`, lang); err != nil {
		t.Fatalf("insert language: %v", err)
	}
	base := token()
	missing := "beta-" + base + "-abcdef"
	translatedClosest := "beta-" + base + "-abcde"
	insertPublishedEntry(t, pool, "post", missing, "en")
	insertPublishedEntry(t, pool, "post", translatedClosest, lang)
	path := "/" + lang + "/blog/" + missing + "/"
	insertNotFoundPath(t, pool, path, 900000002)

	store := NewStore(pool, &testdb.Notifier{})
	list, err := store.Suggestions(context.Background(), 50)
	if err != nil {
		t.Fatalf("Suggestions: %v", err)
	}
	got := findSuggestion(t, list, path)
	want := "/" + lang + "/blog/" + translatedClosest + "/"
	if len(got.SuggestedTargets) == 0 || got.SuggestedTargets[0] != want {
		t.Fatalf("first suggested target = %#v, want first %q", got.SuggestedTargets, want)
	}
}

func TestEditDistance(t *testing.T) {
	tests := []struct {
		a, b string
		want int
	}{
		{"same", "same", 0},
		{"abcde", "abcdef", 1},
		{"abcdef", "abcde", 1},
		{"abcd", "abef", 2},
		{"", "abc", 3},
		{"grüße", "grusse", 3},
	}
	for _, tt := range tests {
		if got := editDistance(tt.a, tt.b); got != tt.want {
			t.Errorf("editDistance(%q, %q) = %d, want %d", tt.a, tt.b, got, tt.want)
		}
	}
}
