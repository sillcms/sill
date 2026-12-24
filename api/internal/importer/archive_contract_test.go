package importer

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/google/uuid"

	"gocms/api/internal/redirects"
	"gocms/api/internal/testdb"
)

// TestArchiveCollisionsMatchWebCases checks the importer against the archive
// cases web/src/lib/archives.test.ts checks against the public site, so an
// archive address one side adds or drops fails on the other.
func TestArchiveCollisionsMatchWebCases(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "web", "test", "site-paths.json"))
	if err != nil {
		t.Fatal(err)
	}
	var contract struct {
		Languages []struct {
			Code      string `json:"code"`
			URLPrefix string `json:"url_prefix"`
			IsDefault bool   `json:"is_default"`
		} `json:"languages"`
		Archives struct {
			Terms []struct{ Taxonomy, Slug, Lang string }
			Posts []struct {
				Count        int
				Langs, Terms []string
			}
			Cases []struct {
				Path, Answer    string
				WithoutFallback string `json:"without_fallback"`
			}
		} `json:"archives"`
	}
	if err := json.Unmarshal(raw, &contract); err != nil {
		t.Fatal(err)
	}
	if len(contract.Archives.Cases) == 0 {
		t.Fatal("site-paths.json has no archive cases")
	}

	pool := testdb.Open(t)
	refs := &importReferences{}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(t.Context(), sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	for _, l := range contract.Languages {
		refs.languages = append(refs.languages, redirects.Language{Code: l.Code, URLPrefix: l.URLPrefix, IsDefault: l.IsDefault})
		if l.IsDefault {
			continue
		}
		exec(`INSERT INTO languages (code, url_prefix, is_default) VALUES ($1, $2, false)
			ON CONFLICT (code) DO UPDATE SET url_prefix = EXCLUDED.url_prefix, active = true`, l.Code, l.URLPrefix)
		t.Cleanup(func() { testdb.RemoveLanguages(t, pool, l.Code) })
	}
	// Cleanups run last first, so the terms go before the languages they use.
	t.Cleanup(func() {
		if _, err := pool.Exec(context.Background(), `DELETE FROM terms`); err != nil {
			t.Errorf("remove terms: %v", err)
		}
	})
	for _, term := range contract.Archives.Terms {
		exec(`INSERT INTO terms (id, taxonomy, slug, name, lang, translation_group) VALUES ($1, $2, $3, $3, $4, $5)`,
			uuid.New(), term.Taxonomy, term.Slug, term.Lang, uuid.New())
	}
	for g, posts := range contract.Archives.Posts {
		for i := range posts.Count {
			group := uuid.New()
			for _, lang := range posts.Langs {
				id := uuid.New()
				exec(`INSERT INTO entries (id, type, slug, lang, translation_group, status, title, published_at)
					VALUES ($1, 'post', $2, $3, $4, 'published', 'Post', now())`, id, fmt.Sprintf("post-%d-%d", g, i), lang, group)
				exec(`INSERT INTO entry_terms (entry_id, term_id) SELECT $1, id FROM terms WHERE slug = ANY($2)`, id, slices.Clone(posts.Terms))
			}
		}
	}

	// An archive leaves out entries of a type without pages, so these fill no page of it.
	for i := range redirects.ArchivePageSize + 1 {
		for _, l := range contract.Languages {
			id := uuid.New()
			exec(`INSERT INTO entries (id, type, slug, lang, translation_group, status, title, published_at)
				VALUES ($1, 'retired-type', $2, $3, $1, 'published', 'Retired', now())`, id, fmt.Sprintf("retired-%d", i), l.Code)
			exec(`INSERT INTO entry_terms (entry_id, term_id) SELECT $1, id FROM terms WHERE lang = $2`, id, l.Code)
		}
	}

	for _, fallback := range []string{"default", "hide"} {
		exec(`INSERT INTO site_settings (id, post_language_fallback) VALUES (true, $1)
			ON CONFLICT (id) DO UPDATE SET post_language_fallback = EXCLUDED.post_language_fallback`, fallback)
		func() {
			tx, err := pool.Begin(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := tx.Rollback(t.Context()); err != nil {
					t.Errorf("roll back archive case transaction: %v", err)
				}
			}()
			for _, c := range contract.Archives.Cases {
				answer := c.Answer
				if fallback == "hide" && c.WithoutFallback != "" {
					answer = c.WithoutFallback
				}
				served, err := publicSitePathServedTx(t.Context(), tx, c.Path, refs)
				if err != nil {
					t.Fatal(err)
				}
				if want := answer != "missing"; served != want {
					t.Errorf("post_language_fallback %q: the public site answers %s with %q, but the import collision check reports served = %v; update redirects.ArchivePage or publicSitePathServedTx to match web/test/site-paths.json",
						fallback, c.Path, answer, served)
				}
			}
		}()
	}
}
