package seocheck

import (
	"encoding/json"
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
		Cases []struct {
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
			if got := ResolveEntrySeo(c.Entry, c.Settings); got != c.Want.ResolvedSeo {
				t.Errorf("ResolveEntrySeo = %+v, want %+v", got, c.Want.ResolvedSeo)
			}
			if got := HasNoindex(c.Entry.Type, c.Entry.Seo, c.Settings); got != c.Want.Noindex {
				t.Errorf("HasNoindex = %v, want %v", got, c.Want.Noindex)
			}
		})
	}
}
