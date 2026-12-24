package model_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"gocms/api/internal/model"
)

func blog() model.Type {
	return model.Type{Key: "post", Label: "Posts", Singular: "post", Plural: "posts", Icon: "newspaper",
		URLPattern: "/blog/{slug}", ListColumns: []string{"title"}}
}

func topic(change ...func(*model.Taxonomy)) model.Taxonomy {
	t := model.Taxonomy{Key: "topic", Label: "Topics", Singular: "topic", Plural: "topics",
		Nested: true, Types: []string{"post", "event"}, URLPattern: "/topics/{slug}"}
	for _, c := range change {
		c(&t)
	}
	return t
}

func withTaxonomies(t *testing.T, taxonomies ...model.Taxonomy) *model.Model {
	t.Helper()
	m, err := model.NewWithTaxonomies([]model.Type{blog(), event()}, taxonomies)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// A new hash publishes the whole site, so a site that declares no taxonomy must
// keep the hash of its types alone.
func TestModelWithoutTaxonomiesKeepsItsHashAndLock(t *testing.T) {
	m := withTaxonomies(t)
	for name, manifest := range map[string]model.Manifest{"admin": m.Manifest(), "public": m.PublicManifest()} {
		types, err := json.Marshal(manifest.Types)
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(types)
		if want := hex.EncodeToString(sum[:]); manifest.ModelHash != want {
			t.Errorf("%s hash = %s, want %s, the hash of the types", name, manifest.ModelHash, want)
		}
		raw, err := json.Marshal(manifest)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(raw), `"taxonomies":[]`) {
			t.Errorf("%s manifest = %s, want an empty list of taxonomies", name, raw)
		}
	}
	lock, err := m.LockJSON()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(lock), "taxonomies") {
		t.Errorf("lock = %s, want no taxonomies in it", lock)
	}
	declared := withTaxonomies(t, topic())
	if declared.Manifest().ModelHash == m.Manifest().ModelHash || declared.PublicManifest().ModelHash == m.PublicManifest().ModelHash {
		t.Error("declaring a taxonomy left the hash as it was")
	}
}

func TestManifestShowsTaxonomies(t *testing.T) {
	got, err := json.Marshal(withTaxonomies(t, topic()).PublicManifest().Taxonomies)
	if err != nil {
		t.Fatal(err)
	}
	want := `[{"key":"topic","label":"Topics","singular":"topic","plural":"topics","nested":true,"types":["post","event"],"url_pattern":"/topics/{slug}"}]`
	if string(got) != want {
		t.Errorf("taxonomies = %s, want %s", got, want)
	}
}

func TestTaxonomyDeclarationErrors(t *testing.T) {
	pattern := func(p string) func(*model.Taxonomy) { return func(t *model.Taxonomy) { t.URLPattern = p } }
	key := func(k string) func(*model.Taxonomy) { return func(t *model.Taxonomy) { t.Key = k } }
	for _, tc := range []struct {
		name       string
		taxonomies []model.Taxonomy
		want       string
	}{
		{"built-in key", []model.Taxonomy{topic(key("category"))}, `taxonomy "category": the key is reserved`},
		{"WordPress's key for tags", []model.Taxonomy{topic(key("post_tag"))}, `taxonomy "post_tag": the key is reserved`},
		{"key used twice", []model.Taxonomy{topic(), topic(pattern(""))}, `taxonomy "topic": declared twice`},
		{"key with a dash", []model.Taxonomy{topic(key("my-topic"))}, `taxonomy "my-topic": the key must be`},
		{"key of 33 characters", []model.Taxonomy{topic(key(strings.Repeat("a", 33)))}, "at most 32 characters"},
		{"no singular", []model.Taxonomy{topic(func(t *model.Taxonomy) { t.Singular = " " })}, `taxonomy "topic": label, singular and plural`},
		{"no types", []model.Taxonomy{topic(func(t *model.Taxonomy) { t.Types = nil })}, `taxonomy "topic": at least one content type`},
		{"undeclared type", []model.Taxonomy{topic(func(t *model.Taxonomy) { t.Types = []string{"recipe"} })}, `taxonomy "topic": type "recipe" is not declared`},
		{"type listed twice", []model.Taxonomy{topic(func(t *model.Taxonomy) { t.Types = []string{"post", "post"} })}, `taxonomy "topic": type "post" is listed twice`},
		{"segment of a type", []model.Taxonomy{topic(pattern("/blog/{slug}"))}, `taxonomy "topic": URL pattern "/blog/{slug}" starts with /blog/, which type "post" uses`},
		{"segment of another taxonomy", []model.Taxonomy{topic(), topic(key("theme"))}, `taxonomy "theme": URL pattern "/topics/{slug}" starts with /topics/, which taxonomy "topic" uses`},
		{"path the server owns", []model.Taxonomy{topic(pattern("/tag/{slug}"))}, `taxonomy "topic": URL pattern "/tag/{slug}" uses a path the server owns`},
		{"two segments", []model.Taxonomy{topic(pattern("/a/b/{slug}"))}, `taxonomy "topic": URL pattern "/a/b/{slug}" must be one lower-case segment`},
		{"no segment", []model.Taxonomy{topic(pattern("/{slug}"))}, `taxonomy "topic": URL pattern "/{slug}" must be one lower-case segment`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := model.NewWithTaxonomies([]model.Type{blog(), event()}, tc.taxonomies)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %v, want it to contain %q", err, tc.want)
			}
		})
	}
	withTaxonomies(t, topic(key(strings.Repeat("a", 32))), topic(key("region"), pattern("")))
}

func TestTaxonomyChangesAgainstTheLock(t *testing.T) {
	raw, err := withTaxonomies(t, topic()).LockJSON()
	if err != nil {
		t.Fatal(err)
	}
	lock, err := model.ParseLock(raw)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		now  []model.Taxonomy
		// breaks and changes are parts of the one line each list has, or "".
		breaks, changes string
	}{
		{"nothing changed", []model.Taxonomy{topic()}, "", ""},
		{"label and pattern", []model.Taxonomy{topic(func(t *model.Taxonomy) { t.Label, t.URLPattern = "Themes", "/themes/{slug}" })}, "", ""},
		{"types in another order", []model.Taxonomy{topic(func(t *model.Taxonomy) { t.Types = []string{"event", "post"} })}, "", ""},
		{"removed", nil, `taxonomy "topic" was removed: its terms are no longer shown`, ""},
		{"renamed", []model.Taxonomy{topic(func(t *model.Taxonomy) { t.Key = "theme" })}, "keep the key and change the label or URL pattern", `taxonomy "theme" is new`},
		{"type dropped", []model.Taxonomy{topic(func(t *model.Taxonomy) { t.Types = []string{"post"} })}, `taxonomy "topic" no longer covers type "event"`, `taxonomy "topic" has other rules`},
		{"no longer nested", []model.Taxonomy{topic(func(t *model.Taxonomy) { t.Nested = false })}, `taxonomy "topic" is no longer nested`, `taxonomy "topic" has other rules`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := withTaxonomies(t, tc.now...)
			for what, check := range map[string]struct {
				got  []string
				want string
			}{"breaks": {m.Breaks(lock), tc.breaks}, "changes": {m.Changes(lock), tc.changes}} {
				switch {
				case check.want == "" && len(check.got) > 0:
					t.Errorf("%s = %q, want none", what, check.got)
				case check.want != "" && (len(check.got) != 1 || !strings.Contains(check.got[0], check.want)):
					t.Errorf("%s = %q, want one line with %q", what, check.got, check.want)
				}
			}
		})
	}
}

func TestTaxonomiesOfAType(t *testing.T) {
	m := withTaxonomies(t, topic(), topic(func(t *model.Taxonomy) {
		t.Key, t.Types, t.URLPattern, t.Nested = "series", []string{"post"}, "", false
	}))
	for _, tc := range []struct {
		name      string
		got, want []string
	}{
		{"of a post", m.TypeTaxonomyKeys("post"), []string{"category", "tag", "topic", "series"}},
		{"of an event", m.TypeTaxonomyKeys("event"), []string{"category", "tag", "topic"}},
		{"of an undeclared type", m.TypeTaxonomyKeys("recipe"), []string{"category", "tag"}},
		{"with archives", m.ArchiveTaxonomyKeys(), []string{"category", "tag", "topic"}},
		{"nested", m.NestedTaxonomyKeys(), []string{"category", "tag", "topic"}},
		{"with their types", m.TaxonomyTypes(), []string{"topic:post", "topic:event", "series:post"}},
	} {
		if !slices.Equal(tc.got, tc.want) {
			t.Errorf("taxonomies %s = %q, want %q", tc.name, tc.got, tc.want)
		}
	}
}
