package terms_test

import (
	"testing"

	"github.com/google/uuid"

	"gocms/api/internal/terms"
	"gocms/api/internal/testdb"
)

// Changing an entry's terms locks the entry and then the terms.
func TestTermRemovalLocksEntriesBeforeTheTerm(t *testing.T) {
	for _, table := range []string{"entry_terms", "entry_draft_terms"} {
		for name, remove := range map[string]func(s *terms.Store, id, kept uuid.UUID) error{
			"merge": func(s *terms.Store, id, kept uuid.UUID) error {
				_, err := s.Merge(t.Context(), id, kept, true)
				return err
			},
			"delete": func(s *terms.Store, id, _ uuid.UUID) error {
				_, err := s.Delete(t.Context(), id, true)
				return err
			},
			"bulk delete": func(s *terms.Store, id, _ uuid.UUID) error {
				return s.BulkDelete(t.Context(), []uuid.UUID{id}, true)
			},
		} {
			t.Run(table+" "+name, func(t *testing.T) {
				pool := testdb.Open(t)
				store := terms.NewStore(pool, &testdb.Notifier{})
				term := createTerm(t, store, tagInput("removed", "en"))
				kept := createTerm(t, store, tagInput("kept", "en"))
				entry := uuid.New()
				for _, sql := range []string{
					`INSERT INTO entries (id, type, slug, lang, translation_group, status, title) VALUES ($1, 'post', 'tagged', 'en', $1, 'published', 'Tagged')`,
					`INSERT INTO entry_drafts (entry_id, type, slug, lang, title) VALUES ($1, 'post', 'tagged', 'en', 'Tagged')`,
				} {
					if _, err := pool.Exec(t.Context(), sql, entry); err != nil {
						t.Fatal(err)
					}
				}
				if _, err := pool.Exec(t.Context(), `INSERT INTO `+table+` (entry_id, term_id) VALUES ($1, $2)`, entry, term.ID); err != nil {
					t.Fatal(err)
				}
				testdb.LocksInOrder(t, pool, func() error { return remove(store, term.ID, kept.ID) },
					`SELECT 1 FROM entries WHERE id = $1 FOR UPDATE`, entry, `SELECT 1 FROM terms WHERE id = $1 FOR SHARE`, term.ID)
			})
		}
	}
}
