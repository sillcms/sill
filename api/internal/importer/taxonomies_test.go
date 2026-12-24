package importer

import (
	"testing"

	"github.com/google/uuid"

	"gocms/api/internal/redirects"
	"gocms/api/internal/testdb"
)

// The server's own model decides here, and it declares no "topic".
func TestArchiveOfAnUndeclaredTaxonomyIsNotServed(t *testing.T) {
	pool := testdb.Open(t)
	id := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO terms (id, taxonomy, lang, slug, name, translation_group) VALUES ($1, 'topic', 'en', 'climate', 'Climate', $1)`, id); err != nil {
		t.Fatal(err)
	}
	tx, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(t.Context()) }() // the test only reads
	refs := &importReferences{languages: []redirects.Language{{Code: "en", IsDefault: true}}}
	for _, path := range []string{"/topic/climate/", "/topics/climate/", "/", "/page/1/"} {
		if served, err := termArchivePathServedTx(t.Context(), tx, path, refs); err != nil || served {
			t.Errorf("a term archive answers %s = %v, %v, want none", path, served, err)
		}
	}
}
