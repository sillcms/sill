package seocheck

import (
	"fmt"
	"slices"

	"github.com/google/uuid"

	"encoding/json"
	"gocms/api/internal/redirects"
	"os"
	"path/filepath"
	"testing"

	"gocms/api/internal/settings"
)

// The same cases pin web/src/lib/seo.ts and sitemap.ts (entry-seo.test.ts).
func TestResolveEntrySeoMatchesWebCases(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "web", "test", "entry-seo.json"))
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		SiteNameFallback string `json:"site_name_fallback"`
		Cases            []struct {
			Name     string          `json:"name"`
			Settings settings.Public `json:"settings"`
			Entry    EntrySeoInput   `json:"entry"`
			Want     struct {
				ResolvedSeo
				Noindex bool `json:"noindex"`
			} `json:"want"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatal(err)
	}
	if len(file.Cases) == 0 {
		t.Fatal("entry-seo.json has no cases")
	}
	for _, c := range file.Cases {
		t.Run(c.Name, func(t *testing.T) {
			if got := ResolveEntrySeo(c.Entry, c.Settings, file.SiteNameFallback); got != c.Want.ResolvedSeo {
				t.Errorf("ResolveEntrySeo = %+v, want %+v", got, c.Want.ResolvedSeo)
			}
			if got := HasNoindex(c.Entry.Type, c.Entry.Seo, c.Settings); got != c.Want.Noindex {
				t.Errorf("HasNoindex = %v, want %v", got, c.Want.Noindex)
			}
		})
	}
}

// The same cases pin the renderer's llms.txt (entry-seo.test.ts).
func TestLLMsMembersMatchWebCases(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "web", "test", "entry-seo.json"))
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		LLMs struct {
			Languages []struct {
				Code      string `json:"code"`
				URLPrefix string `json:"url_prefix"`
				IsDefault bool   `json:"is_default"`
			} `json:"languages"`
			Cases []struct {
				Name     string          `json:"name"`
				Settings settings.Public `json:"settings"`
				Entries  []struct {
					Type  string `json:"type"`
					Lang  string `json:"lang"`
					Slug  string `json:"slug"`
					Count int    `json:"count"`
				} `json:"entries"`
				Excluded []string `json:"excluded"`
			} `json:"cases"`
		} `json:"llms"`
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatal(err)
	}
	if len(file.LLMs.Cases) == 0 {
		t.Fatal("entry-seo.json has no llms cases")
	}
	var langs []redirects.Language
	for _, l := range file.LLMs.Languages {
		langs = append(langs, redirects.Language{Code: l.Code, URLPrefix: l.URLPrefix, IsDefault: l.IsDefault})
	}
	for _, c := range file.LLMs.Cases {
		t.Run(c.Name, func(t *testing.T) {
			var rows []row
			places := map[[2]string]int64{}
			for _, g := range c.Entries {
				for i := 1; i <= g.Count; i++ { // 1 is the newest
					slug := g.Slug
					if g.Count > 1 {
						slug = fmt.Sprintf("%s-%d", g.Slug, i)
					}
					places[[2]string{g.Lang, g.Type}]++
					rows = append(rows, row{id: uuid.New(), typ: g.Type, lang: g.Lang, slug: slug, title: slug, place: places[[2]string{g.Lang, g.Type}]})
				}
			}
			members := llmsMembers(rows, langs, c.Settings)
			var listed, want []string
			for _, r := range rows {
				if members[r.id] {
					listed = append(listed, r.slug)
				}
				if !slices.Contains(c.Excluded, r.slug) {
					want = append(want, r.slug)
				}
			}
			if !slices.Equal(listed, want) {
				t.Errorf("llmsMembers lists %v, want %v", listed, want)
			}
		})
	}
}
